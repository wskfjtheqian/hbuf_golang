package canal

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-mysql-org/go-mysql/client"
	"github.com/go-mysql-org/go-mysql/mysql"
	"github.com/go-mysql-org/go-mysql/replication"
	"github.com/pingcap/errors"
	"github.com/pingcap/tidb/pkg/parser"
	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

// canal will retry fetching unknown table's meta after UnknownTableRetryPeriod
var (
	UnknownTableRetryPeriod = time.Second * time.Duration(10)
	ErrExcludedTable        = errors.New("excluded table meta")
)

var systemSchemas = map[ddl.SchemaName]struct{}{
	"information_schema": {},
	"performance_schema": {},
	"mysql":              {},
	"sys":                {},
}

func NewCanal(ctx context.Context) *Canal {
	return &Canal{
		ctx:               ctx,
		parser:            parser.New(),
		eventHandler:      &DummyEventHandler{},
		filterSchemaCache: make(map[ddl.SchemaName]bool),
		filterTableCache:  make(map[ddl.TableName]bool),
	}
}

type Canal struct {
	ctx          context.Context
	cfg          atomic.Pointer[Config]
	conn         *client.Conn
	parser       *parser.Parser
	master       masterInfo
	database     atomic.Pointer[ddl.Database]
	syncer       *replication.BinlogSyncer
	delay        atomic.Uint32
	eventHandler EventHandler

	excludeSchemas    []*regexp.Regexp
	includeSchemas    []*regexp.Regexp
	excludeTables     []*regexp.Regexp
	includeTables     []*regexp.Regexp
	filterSchemaCache map[ddl.SchemaName]bool
	filterTableCache  map[ddl.TableName]bool
	lock              sync.Mutex
	connLock          sync.Mutex
	filterSchemaLock  sync.RWMutex
	filterTableLock   sync.RWMutex
}

func (c *Canal) Delay() uint32 {
	return c.delay.Load()
}

func (c *Canal) SetConfig(ctx context.Context, cfg *Config) error {
	if cfg.Dialer == nil {
		dialer := &net.Dialer{}
		cfg.Dialer = dialer.DialContext
	}

	c.filterSchemaLock.Lock()
	defer c.filterSchemaLock.Unlock()

	c.filterTableLock.Lock()
	defer c.filterTableLock.Unlock()

	for _, item := range cfg.ExcludeSchemas {
		compile, err := regexp.Compile(item)
		if err != nil {
			return err
		}
		c.excludeSchemas = append(c.excludeSchemas, compile)
	}

	for _, item := range cfg.IncludeSchemas {
		compile, err := regexp.Compile(item)
		if err != nil {
			return err
		}
		c.includeSchemas = append(c.includeSchemas, compile)
	}

	for _, item := range cfg.ExcludeTables {
		compile, err := regexp.Compile(item)
		if err != nil {
			return err
		}
		c.excludeTables = append(c.excludeTables, compile)
	}

	for _, item := range cfg.IncludeTables {
		compile, err := regexp.Compile(item)
		if err != nil {
			return err
		}
		c.includeTables = append(c.includeTables, compile)
	}
	c.cfg.Store(cfg)

	err := c.checkBinlogRowFormat(ctx)
	if err != nil {
		return err
	}
	c.syncer, err = c.prepareSyncer(cfg)
	if err != nil {
		return err
	}

	return nil
}

func (c *Canal) connect(ctx context.Context, options ...client.Option) (*client.Conn, error) {
	cfg := c.cfg.Load()
	if cfg == nil {
		return nil, errors.New("config is nil")
	}
	return client.ConnectWithDialer(ctx, "", cfg.Host,
		cfg.User, cfg.Password, "", cfg.Dialer, options...)
}

func (c *Canal) Execute(ctx context.Context, cmd string, args ...any) (rr *mysql.Result, err error) {
	c.connLock.Lock()
	defer c.connLock.Unlock()
	argF := make([]client.Option, 0)
	cfg := c.cfg.Load()
	if cfg == nil {
		return nil, errors.New("config is nil")
	}
	if cfg.TLSConfig != nil {
		argF = append(argF, func(conn *client.Conn) error {
			conn.SetTLSConfig(cfg.TLSConfig)
			return nil
		})
	}

	retryNum := 3
	for range retryNum {
		if c.conn == nil {
			c.conn, err = c.connect(ctx, argF...)
			if err != nil {
				return nil, errors.Trace(err)
			}
		}

		rr, err = c.conn.Execute(cmd, args...)
		if err != nil {
			if mysql.ErrorEqual(err, mysql.ErrBadConn) {
				c.conn.Close()
				c.conn = nil
				continue
			}
			return nil, err
		}
		break
	}
	return rr, err
}

func (c *Canal) SetGTID(ctx context.Context, gtId *mysql.GTIDSet) {
	c.master.UpdateGTIDSet(ctx, *gtId)
}

func (c *Canal) GetMasterGTIDSet(ctx context.Context) (mysql.GTIDSet, error) {

	cfg := c.cfg.Load()
	if cfg == nil {
		return nil, errors.New("config is nil")
	}
	query := ""
	switch cfg.Flavor {
	case mysql.MariaDBFlavor:
		query = "SELECT @@GLOBAL.gtid_current_pos"
	default:
		query = "SELECT @@GLOBAL.GTID_EXECUTED"
	}
	rr, err := c.Execute(ctx, query)
	if err != nil {
		return nil, herror.Wrap(err)
	}
	gx, err := rr.GetString(0, 0)
	if err != nil {
		return nil, herror.Wrap(err)
	}
	gTid, err := mysql.ParseGTIDSet(cfg.Flavor, gx)
	if err != nil {
		return nil, herror.Wrap(err)
	}

	return gTid, nil
}

func (c *Canal) SetDatabase(database *ddl.Database) {
	c.database.Store(database)
}
func (c *Canal) GetDatabase(ctx context.Context) (*ddl.Database, error) {
	db := c.database.Load()
	if db != nil {
		return db, nil
	}
	list, err := c.GetSchemaList(ctx)
	if err != nil {
		return nil, err
	}

	index := make(map[ddl.SchemaName]*ddl.Schema)
	for _, schema := range list {
		index[schema.Name] = schema
	}

	db = &ddl.Database{
		Index:   index,
		Schemas: list,
	}

	c.database.Store(db)
	return db, nil
}

func (c *Canal) GetSchemaList(ctx context.Context) ([]*ddl.Schema, error) {
	query := "SELECT SCHEMA_NAME FROM INFORMATION_SCHEMA.SCHEMATA"
	rr, err := c.Execute(ctx, query)
	if err != nil {
		return nil, herror.Wrap(err)
	}
	schemas := make([]*ddl.Schema, 0)
	for _, value := range rr.Values {
		if len(value) == 0 || c.isSystemSchema(ddl.SchemaName(value[0].AsString())) {
			continue
		}
		list, err := c.GetTableList(ctx, ddl.SchemaName(value[0].AsString()))
		if err != nil {
			return nil, err
		}
		maps := make(map[ddl.TableName]*ddl.Table)
		for _, table := range list {
			maps[ddl.TableName(table.Name)] = table
		}
		schemas = append(schemas, &ddl.Schema{
			Name:   ddl.SchemaName(value[0].AsString()),
			Tables: list,
			Index:  maps,
		})
	}
	return schemas, nil
}

func (c *Canal) GetTableList(ctx context.Context, schema ddl.SchemaName) ([]*ddl.Table, error) {
	// 只取基表：视图的 SHOW CREATE TABLE 返回 CREATE VIEW 语句，ParseTable 会返回 nil。
	query := "SELECT TABLE_NAME FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_TYPE = 'BASE TABLE'"
	rr, err := c.Execute(ctx, query, string(schema))
	if err != nil {
		return nil, herror.Wrap(err)
	}
	tables := make([]*ddl.Table, 0)
	for _, value := range rr.Values {
		if len(value) == 0 {
			continue
		}

		table, err := c.GetTable(ctx, schema, ddl.TableName(value[0].AsString()))
		if err != nil {
			return nil, err
		}
		if table == nil {
			continue
		}
		tables = append(tables, table)
	}
	return tables, nil
}

func (c *Canal) GetTable(ctx context.Context, schema ddl.SchemaName, name ddl.TableName) (*ddl.Table, error) {
	query := "SHOW CREATE TABLE `" + string(schema) + "`.`" + string(name) + "`"
	rr, err := c.Execute(ctx, query)
	if err != nil {
		return nil, herror.Wrap(err)
	}
	// SHOW CREATE TABLE 返回两列：表名 + 建表语句。
	if len(rr.Values) == 0 || len(rr.Values[0]) < 2 {
		return nil, errors.New("table not found")
	}

	stmts, _, err := c.parser.Parse(string(rr.Values[0][1].AsString()), "", "")
	if err != nil {
		return nil, herror.Wrap(err)
	}
	return ParseTable(name, stmts), nil
}

// isSystemSchema 判断是否为系统库。
func (c *Canal) isSystemSchema(name ddl.SchemaName) bool {
	_, ok := systemSchemas[ddl.SchemaName(strings.ToLower(string(name)))]
	return ok
}

// FilterSchema 过滤库：系统库与 exclude 优先排除；include 为空表示不限制，否则仅放行命中的库。
func (c *Canal) FilterSchema(name ddl.SchemaName) bool {
	c.filterSchemaLock.RLock()
	if val, ok := c.filterSchemaCache[name]; ok {
		c.filterSchemaLock.RUnlock()
		return val
	}
	c.filterSchemaLock.RUnlock()

	c.filterSchemaLock.Lock()
	defer c.filterSchemaLock.Unlock()

	if val, ok := c.filterSchemaCache[name]; ok {
		return val
	}

	if c.isSystemSchema(name) {
		c.filterSchemaCache[name] = false
		return false
	}

	for _, exclude := range c.excludeSchemas {
		if exclude.MatchString(string(name)) {
			c.filterSchemaCache[name] = false
			return false
		}
	}

	if len(c.includeSchemas) == 0 {
		c.filterSchemaCache[name] = true
		return true
	}
	for _, include := range c.includeSchemas {
		if include.MatchString(string(name)) {
			c.filterSchemaCache[name] = true
			return true
		}
	}

	c.filterSchemaCache[name] = false
	return false
}

// FilterTable 过滤表：系统表与 exclude 优先排除；include 为空表示不限制，否则仅放行命中的表。
func (c *Canal) FilterTable(table ddl.TableName) bool {
	c.filterTableLock.RLock()
	if val, ok := c.filterTableCache[table]; ok {
		c.filterTableLock.RUnlock()
		return val
	}
	c.filterTableLock.RUnlock()

	c.filterTableLock.Lock()
	defer c.filterTableLock.Unlock()

	if val, ok := c.filterTableCache[table]; ok {
		return val
	}

	for _, exclude := range c.excludeTables {
		if exclude.MatchString(string(table)) {
			c.filterTableCache[table] = false
			return false
		}
	}

	if len(c.includeTables) == 0 {
		c.filterTableCache[table] = true
		return true
	}
	for _, include := range c.includeTables {
		c.filterTableCache[table] = true
		if include.MatchString(string(table)) {
			return true
		}
	}
	c.filterTableCache[table] = false
	return false
}

// SyncedPosition 同步位置。
func (c *Canal) SyncedPosition() mysql.Position {
	return c.master.Position()
}

// SyncedTimestamp 同步时间戳。
func (c *Canal) SyncedTimestamp() uint32 {
	return c.master.Timestamp()
}

// SyncedGTIDSet 同步 GTID 集合。
func (c *Canal) SyncedGTIDSet() mysql.GTIDSet {
	return c.master.GTIDSet()
}

func (c *Canal) StartFromGTID(set mysql.GTIDSet) error {
	c.master.UpdateGTIDSet(c.ctx, set)

	return c.run(c.ctx)
}

func (c *Canal) Run() error {
	return c.run(c.ctx)
}

func (c *Canal) cancel() {

}

func (c *Canal) Close(ctx context.Context) {
	hlog.Info(ctx, "closing canal")
	c.lock.Lock()
	defer c.lock.Unlock()

	c.cancel()
	c.syncer.Close()
	c.connLock.Lock()
	if c.conn != nil {
		c.conn.Close()
		c.conn = nil
	}
	c.connLock.Unlock()

	_ = c.eventHandler.OnPosSynced(nil, c.master.Position(), c.master.GTIDSet(), true)
}

func (c *Canal) prepareSyncer(config *Config) (*replication.BinlogSyncer, error) {
	cfg := replication.BinlogSyncerConfig{
		ServerID:                config.ServerID,
		Flavor:                  config.Flavor,
		User:                    config.User,
		Password:                config.Password,
		Charset:                 config.Charset,
		HeartbeatPeriod:         config.HeartbeatPeriod,
		ReadTimeout:             config.ReadTimeout,
		UseDecimal:              config.UseDecimal,
		ParseTime:               config.ParseTime,
		SemiSyncEnabled:         config.SemiSyncEnabled,
		MaxReconnectAttempts:    config.MaxReconnectAttempts,
		DisableRetrySync:        config.DisableRetrySync,
		TimestampStringLocation: config.TimestampStringLocation,
		TLSConfig:               config.TLSConfig,
		Dialer:                  config.Dialer,
		Localhost:               config.Localhost,
		EventCacheCount:         config.EventCacheCount,
		FillZeroLogPos:          config.FillZeroLogPos,
		//Logger:                  config.Logger,
		RowsEventDecodeFunc: func(event *replication.RowsEvent, data []byte) error {
			pos, err := event.DecodeHeader(data)
			if err != nil {
				return err
			}

			if !c.FilterSchema(ddl.SchemaName(event.Table.Schema)) {
				return nil
			}
			if !c.FilterTable(ddl.TableName(event.Table.Table)) {
				return nil
			}

			return event.DecodeData(pos, data)
		},
	}

	if strings.Contains(config.Host, "/") {
		cfg.Host = config.Host
	} else {
		host, port, err := net.SplitHostPort(config.Host)
		if err != nil {
			return nil, herror.NewError(fmt.Sprintf("invalid MySQL address format %s, must host:port", config.Host))
		}
		portNumber, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return nil, herror.Wrap(err)
		}

		cfg.Host = host
		cfg.Port = uint16(portNumber)
	}

	return replication.NewBinlogSyncer(cfg), nil
}

// CheckBinlogRowImage checks MySQL binlog row image, must be in FULL, MINIMAL, NOBLOB
func (c *Canal) CheckBinlogRowImage(ctx context.Context, image string) error {
	cfg := c.cfg.Load()
	if cfg == nil {
		return herror.NewError("config is nil")
	}
	if cfg.Flavor == mysql.MySQLFlavor {
		res, err := c.Execute(ctx, `SHOW GLOBAL VARIABLES LIKE 'binlog_row_image'`)
		if err != nil {
			return herror.Wrap(err)
		}
		// MySQL has binlog row image from 5.6, so older will return empty
		rowImage, _ := res.GetString(0, 1)
		if rowImage != "" && !strings.EqualFold(rowImage, image) {
			return herror.NewError(fmt.Sprintf("MySQL uses %s binlog row image, but we want %s", rowImage, image))
		}
	}

	return nil
}

func (c *Canal) checkBinlogRowFormat(ctx context.Context) error {
	res, err := c.Execute(ctx, `SHOW GLOBAL VARIABLES LIKE 'binlog_format';`)
	if err != nil {
		return herror.Wrap(err)
	} else if f, _ := res.GetString(0, 1); f != "ROW" {
		return herror.NewError(fmt.Sprintf("binlog must ROW format, but %s now", f))
	}

	return nil
}

func (c *Canal) updateTable(header *replication.EventHeader, db string, table string) error {

	return nil
}
