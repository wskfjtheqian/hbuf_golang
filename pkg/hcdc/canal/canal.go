package canal

import (
	"context"
	"database/sql"
	"database/sql/driver"
	stderrors "errors"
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
	gosqldriver "github.com/go-sql-driver/mysql"
	"github.com/pingcap/errors"
	"github.com/pingcap/tidb/pkg/parser"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

// canal will retry fetching unknown table's meta after UnknownTableRetryPeriod
var (
	UnknownTableRetryPeriod = time.Second * time.Duration(10)
	ErrExcludedTable        = errors.New("excluded table meta")
)

// 命名类型：canal/doris 运行期使用的强类型别名，与生成结构分离。
type InstanceId int64

func (i InstanceId) String() string {
	return strconv.FormatInt(int64(i), 10)
}

type SchemaName string
type TableName string
type ColumnName string

var systemSchemas = map[string]struct{}{
	"information_schema": {},
	"performance_schema": {},
	"mysql":              {},
	"sys":                {},
}

func NewCanal(ctx context.Context) *Canal {
	return &Canal{
		ctx:               ctx,
		parser:            parser.New(),
		filterSchemaCache: make(map[string]bool),
		filterTableCache:  make(map[string]bool),
	}
}

type Canal struct {
	ctx          context.Context
	cfg          atomic.Pointer[Config]
	db           *sql.DB
	parser       *parser.Parser
	master       masterInfo
	database     ddl.Database
	syncer       *replication.BinlogSyncer
	delay        atomic.Uint32
	eventHandler *LogEvent
	monitor      *Monitor // 监控器：透传给 eventHandler 做采集埋点。

	excludeSchemas    []*regexp.Regexp
	includeSchemas    []*regexp.Regexp
	excludeTables     []*regexp.Regexp
	includeTables     []*regexp.Regexp
	filterSchemaCache map[string]bool
	filterTableCache  map[string]bool
	lock              sync.Mutex
	connLock          sync.Mutex
	filterSchemaLock  sync.RWMutex
	filterTableLock   sync.RWMutex
	dbLock            sync.RWMutex
}

func (c *Canal) Delay() uint32 {
	return c.delay.Load()
}

// SetMonitor 挂载监控器（透传给日志采集端），nil 关闭统计。
func (c *Canal) SetMonitor(m *Monitor) {
	c.monitor = m
	if c.eventHandler != nil {
		c.eventHandler.SetMonitor(m)
	}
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

	c.eventHandler = NewLogEvent(cfg.LogDir, cfg.Duration, uint32(cfg.BatchSize), cfg.InstanceId)
	c.eventHandler.SetMonitor(c.monitor)
	c.cfg.Store(cfg)

	err := c.checkBinlogRowFormat(ctx)
	if err != nil {
		return err
	}
	c.checkBinlogRowMetadata(ctx)
	monitor := c.monitor
	monitor.Register(cfg.InstanceId)
	c.eventHandler.Run()

	go func() {
		ctx1 := hlog.NewContext()
		err := func() error {
			if err := c.Dump(ctx1); err != nil {
				return err
			}
			syncer, err := c.prepareSyncer(cfg)
			if err != nil {
				return err
			}
			c.syncer = syncer

			return c.run(ctx1)
		}()
		if err != nil && !stderrors.Is(err, context.Canceled) {
			monitor.CaptureError(cfg.InstanceId)
		}
	}()

	return nil
}

// dialSeq 生成唯一注册名（go-sql-driver 的 RegisterDialContext/RegisterTLSConfig
// 均为全局注册，唯一名避免并发实例相互覆盖）。
var dialSeq atomic.Int64

// openDB 用源库配置建 database/sql 连接池（DSN 直连 tcp；自定义 Dialer 注册为唯一
// 拨号名，TLS 注册为唯一 tls 名，避免并发实例相互覆盖）。单连接池（MaxOpenConns=1）：
// dump 的一致性快照事务要求全程同一连接，Execute 本身有 connLock 全局串行，无并发损失。
func (c *Canal) openDB(cfg *Config) (*sql.DB, error) {
	dsn := fmt.Sprintf("%s:%s@tcp(%s)/", cfg.User, cfg.Password, cfg.Host)
	params := ""
	if cfg.TLSConfig != nil {
		tlsName := fmt.Sprintf("hbuf-canal-tls-%d", dialSeq.Add(1))
		if err := gosqldriver.RegisterTLSConfig(tlsName, cfg.TLSConfig); err != nil {
			return nil, herror.Wrap(err)
		}
		params = "?tls=" + tlsName
	}
	if cfg.Dialer != nil {
		name := fmt.Sprintf("hbuf-canal-%d", dialSeq.Add(1))
		gosqldriver.RegisterDialContext(name, func(ctx context.Context, addr string) (net.Conn, error) {
			return cfg.Dialer(ctx, "tcp", addr)
		})
		dsn = fmt.Sprintf("%s:%s@%s(%s)/%s", cfg.User, cfg.Password, name, cfg.Host, params)
	} else {
		dsn += params
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// Execute 在源库执行查询并返回完整结果集。连接由 database/sql 池管理，
// ErrBadConn 时重建连接重试（与原 go-mysql client 语义一致）。
func (c *Canal) Execute(ctx context.Context, cmd string, args ...any) (*Result, error) {
	c.connLock.Lock()
	defer c.connLock.Unlock()
	cfg := c.cfg.Load()
	if cfg == nil {
		return nil, errors.New("config is nil")
	}

	var rr *Result
	var err error
	for range 3 {
		if c.db == nil {
			if c.db, err = c.openDB(cfg); err != nil {
				return nil, errors.Trace(err)
			}
		}
		rr, err = c.query(ctx, cmd, args...)
		if err != nil {
			if stderrors.Is(err, driver.ErrBadConn) {
				_ = c.db.Close()
				c.db = nil
				continue
			}
			return nil, err
		}
		return rr, nil
	}
	return nil, err
}

// query 执行查询并把全部行读入 Result（值字符串化），供 GetString/Values 访问。
// 需先读完并关闭结果集，同连接上再发新查询才能避免 busy buffer 死锁。
func (c *Canal) query(ctx context.Context, cmd string, args ...any) (*Result, error) {
	rows, err := c.db.QueryContext(ctx, cmd, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := &Result{}
	if result.Columns, err = rows.Columns(); err != nil {
		return nil, err
	}
	for rows.Next() {
		// 用 []any 而非 []driver.Value 接收：driver.Value 是定义类型（非 any 别名），
		// *driver.Value 无法接收 NULL（database/sql 只对 *any 支持 NULL 赋 nil）。
		values := make([]any, len(result.Columns))
		scanArgs := make([]any, len(result.Columns))
		for i := range values {
			scanArgs[i] = &values[i]
		}
		if err := rows.Scan(scanArgs...); err != nil {
			return nil, err
		}
		strs := make([]string, 0, len(values))
		for _, v := range values {
			strs = append(strs, valueString(v))
		}
		result.Values = append(result.Values, strs)
	}
	return result, rows.Err()
}

// Result 一次查询的完整结果集（值已字符串化），替代 go-mysql client 的 mysql.Result。
type Result struct {
	Columns []string
	Values  [][]string
}

// GetString 返回第 i 行第 j 列的值，越界报错。
func (r *Result) GetString(i, j int) (string, error) {
	if r == nil || i >= len(r.Values) || j >= len(r.Values[i]) {
		return "", errors.New("result index out of range")
	}
	return r.Values[i][j], nil
}

// valueString 把查询结果值转为字符串，NULL 为空串（与原 mysql.FieldValue.AsString 一致）。
func valueString(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case []byte:
		return string(t)
	case string:
		return t
	default:
		return fmt.Sprint(t)
	}
}

func (c *Canal) SetGTID(gtId mysql.GTIDSet) {
	c.master.UpdateGTIDSet(gtId)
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
	c.dbLock.Lock()
	defer c.dbLock.Unlock()
	c.database = *database
}
func (c *Canal) GetDatabase(ctx context.Context) (*ddl.Database, error) {
	c.dbLock.RLock()
	db := c.database
	c.dbLock.RUnlock()
	if len(db.Schema) > 0 {
		return &db, nil
	}
	list, err := c.GetSchemaList(ctx)
	if err != nil {
		return nil, err
	}

	index := make(map[string]*ddl.Schema)
	for _, schema := range list {
		index[schema.Name] = schema
	}

	db = ddl.Database{
		Map:    index,
		Schema: list,
	}

	c.dbLock.Lock()
	c.database = db
	c.dbLock.Unlock()
	return &db, nil
}

func (c *Canal) GetSchemaList(ctx context.Context) ([]*ddl.Schema, error) {
	// 按字典序返回：dump 遍历顺序可确定，断点续传的执行路径可复现。
	query := "SELECT SCHEMA_NAME FROM INFORMATION_SCHEMA.SCHEMATA ORDER BY SCHEMA_NAME"
	rr, err := c.Execute(ctx, query)
	if err != nil {
		return nil, herror.Wrap(err)
	}
	schemas := make([]*ddl.Schema, 0)
	for _, value := range rr.Values {
		if len(value) == 0 || c.isSystemSchema(value[0]) {
			continue
		}
		list, err := c.GetTableList(ctx, value[0])
		if err != nil {
			return nil, err
		}
		schemas = append(schemas, &ddl.Schema{
			Name:  value[0],
			Table: list,
			Map:   make(map[string]*ddl.Table, len(list)),
		})
		for _, table := range list {
			schemas[len(schemas)-1].Map[table.Name] = table
		}
	}
	return schemas, nil
}

func (c *Canal) GetTableList(ctx context.Context, schema string) ([]*ddl.Table, error) {
	// 只取基表：视图的 SHOW CREATE TABLE 返回 CREATE VIEW 语句，ParseTable 会返回 nil。
	// 按字典序返回：dump 遍历顺序可确定，断点续传的执行路径可复现。
	query := "SELECT TABLE_NAME FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_TYPE = 'BASE TABLE' ORDER BY TABLE_NAME"
	rr, err := c.Execute(ctx, query, string(schema))
	if err != nil {
		return nil, herror.Wrap(err)
	}
	tables := make([]*ddl.Table, 0)
	for _, value := range rr.Values {
		if len(value) == 0 {
			continue
		}

		table, err := c.GetTable(ctx, schema, value[0])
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

func (c *Canal) GetTable(ctx context.Context, schema string, name string) (*ddl.Table, error) {
	query := "SHOW CREATE TABLE `" + string(schema) + "`.`" + string(name) + "`"
	rr, err := c.Execute(ctx, query)
	if err != nil {
		return nil, herror.Wrap(err)
	}
	// SHOW CREATE TABLE 返回两列：表名 + 建表语句。
	if len(rr.Values) == 0 || len(rr.Values[0]) < 2 {
		return nil, errors.New("table not found")
	}

	stmts, _, err := c.parser.Parse(rr.Values[0][1], "", "")
	if err != nil {
		return nil, herror.Wrap(err)
	}
	return ParseTable(name, stmts), nil
}

// isSystemSchema 判断是否为系统库。
func (c *Canal) isSystemSchema(name string) bool {
	_, ok := systemSchemas[strings.ToLower(name)]
	return ok
}

// FilterSchema 过滤库：系统库与 exclude 优先排除；include 为空表示不限制，否则仅放行命中的库。
func (c *Canal) FilterSchema(name string) bool {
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
		if exclude.MatchString(name) {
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
func (c *Canal) FilterTable(table string) bool {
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
		if exclude.MatchString(table) {
			c.filterTableCache[table] = false
			return false
		}
	}

	if len(c.includeTables) == 0 {
		c.filterTableCache[table] = true
		return true
	}
	for _, include := range c.includeTables {
		if include.MatchString(table) {
			c.filterTableCache[table] = true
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

// SyncedGTIDSet 同步 GTID 集合。永不返回 nil 接口：位点尚未设置时返回空集合
// （IsEmpty 为 true，Contain/Equal 安全），外部无需判空即可调用。
func (c *Canal) SyncedGTIDSet() mysql.GTIDSet {
	return c.master.GTIDSet()
}

func (c *Canal) StartFromGTID(set mysql.GTIDSet) error {
	c.master.UpdateGTIDSet(set)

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
	if c.db != nil {
		_ = c.db.Close()
		c.db = nil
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
		Dialer:                  client.Dialer(config.Dialer),
		Localhost:               config.Localhost,
		EventCacheCount:         config.EventCacheCount,
		FillZeroLogPos:          config.FillZeroLogPos,
		//Logger:                  config.Logger,
		RowsEventDecodeFunc: func(event *replication.RowsEvent, data []byte) error {
			pos, err := event.DecodeHeader(data)
			if err != nil {
				return err
			}

			if !c.FilterSchema(string(event.Table.Schema)) {
				return nil
			}
			if !c.FilterTable(string(event.Table.Table)) {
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

// checkBinlogRowMetadata 检查 binlog_row_metadata 配置并给出提示（仅日志，不阻断）：
// FULL（MariaDB 10.5+）或 MySQL（默认携带列名）时行事件 TableMap 含列名，引擎可
// 按列名校验结构一致性、识别静默改表；NO_LOG（MariaDB 默认）时无列名，仅能按
// 列数/类型序列兜底。变量不存在（MySQL）静默跳过。
func (c *Canal) checkBinlogRowMetadata(ctx context.Context) {
	res, err := c.Execute(ctx, `SHOW GLOBAL VARIABLES LIKE 'binlog_row_metadata';`)
	if err != nil {
		hlog.Warn(ctx, "query binlog_row_metadata failed: %v", err)
		return
	}
	if len(res.Values) == 0 {
		return
	}
	v, _ := res.GetString(0, 1)
	switch strings.ToUpper(v) {
	case "NO_LOG", "MINIMAL":
		hlog.Warn(ctx, "binlog_row_metadata=%s: rows event carries no column names, "+
			"silent schema change can only be detected by column count/type; "+
			"consider SET GLOBAL binlog_row_metadata=FULL for stronger consistency check", v)
	case "FULL":
		hlog.Info(ctx, "binlog_row_metadata=FULL: column names available, schema consistency check enabled")
	}
}
