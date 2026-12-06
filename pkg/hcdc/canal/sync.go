package canal

import (
	"context"
	stderrors "errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-mysql-org/go-mysql/mysql"
	"github.com/go-mysql-org/go-mysql/replication"
	"github.com/go-mysql-org/go-mysql/utils"
	gosqldriver "github.com/go-sql-driver/mysql"
	"github.com/pingcap/errors"
	"github.com/pingcap/tidb/pkg/parser/ast"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

func (c *Canal) run(ctx context.Context) error {
	defer func() {
		c.cancel()
	}()

	c.master.UpdateTimestamp(uint32(utils.Now().Unix()))

	if err := c.runSyncBinlog(ctx); err != nil {
		if errors.Cause(err) != context.Canceled {
			hlog.Error(ctx, "canal start sync binlog err %v", err)
			return errors.Trace(err)
		}
	}
	return nil
}

func (c *Canal) startSyncer(ctx context.Context) (*replication.BinlogStreamer, error) {
	gtId := c.master.GTIDSet()
	if gtId == nil || (gtId).IsEmpty() {
		return nil, herror.NewError("gtid is nil")
	}

	clone := (gtId).Clone()
	s, err := c.syncer.StartSyncGTID(gtId)
	if err != nil {
		return nil, herror.NewError(fmt.Sprintf("start sync replication at GTID set %v error %v", gtId, err))
	}
	hlog.Info(ctx, "start sync binlog at GTID set %v", clone)
	return s, nil
}
func (c *Canal) runSyncBinlog(ctx context.Context) error {
	s, err := c.startSyncer(ctx)
	if err != nil {
		return err
	}

	for {
		ctx = hlog.WithContext(ctx, "")
		ev, err := s.GetEvent(ctx)
		if err != nil {
			return herror.Wrap(err)
		}

		c.updateReplicationDelay(ev)

		switch e := ev.Event.(type) {
		case *replication.RotateEvent:
			if ev.Header.Timestamp == 0 {
				fakeRotateLogName := string(e.NextLogName)
				hlog.Info(ctx, "received fake rotate event %s", fakeRotateLogName)

				if fakeRotateLogName != c.master.Position().Name {
					hlog.Info(ctx, "log name changed, the fake rotate event will be handled as a real rotate event")
				} else {
					continue
				}
			}
		}

		err = c.handleEvent(ctx, ev)
		if err != nil {
			return err
		}
	}
}

func (c *Canal) updateReplicationDelay(ev *replication.BinlogEvent) {
	var newDelay uint32
	now := uint32(utils.Now().Unix())
	if now >= ev.Header.Timestamp {
		newDelay = now - ev.Header.Timestamp
	}
	c.delay.Store(newDelay)
	// 埋采集滞后指标（源库位点时间 vs 当前，最近值），供监控端判断同步健康度。
	if c.monitor != nil {
		if cfg := c.cfg.Load(); cfg != nil {
			c.monitor.ReplicationDelay(cfg.InstanceId, int64(newDelay))
		}
	}
}

func (c *Canal) handleEvent(ctx context.Context, ev *replication.BinlogEvent) error {
	savePos := false
	force := false
	pos := c.master.Position()
	var err error

	curPos := pos.Pos
	pos.Pos = ev.Header.LogPos

	switch e := ev.Event.(type) {
	case *replication.RotateEvent:
		pos.Name = string(e.NextLogName)
		pos.Pos = uint32(e.Position)
		hlog.Info(ctx, "rotate binlog pos %v", pos)
		savePos = true
		force = true
		if err = c.eventHandler.OnRotate(ev.Header, e); err != nil {
			return herror.Wrap(err)
		}
	case *replication.RowsEvent:
		// we only focus row based event
		if err := c.handleRowsEvent(ctx, ev); err != nil {
			hlog.Error(ctx, "handle rows event %v pos %d", err, curPos)
			return herror.Wrap(err)
		}
		return nil
	case *replication.TransactionPayloadEvent:
		// handle subevent row by row
		ev := ev.Event.(*replication.TransactionPayloadEvent)
		for _, subEvent := range ev.Events {
			err = c.handleEvent(ctx, subEvent)
			if err != nil {
				hlog.Error(ctx, "handle transaction payload subevent %v", err)
				return herror.Wrap(err)
			}
		}
		return nil
	case *replication.XIDEvent:
		savePos = true
		// try to save the position later
		if err := c.eventHandler.OnXID(ev.Header, pos); err != nil {
			return herror.Wrap(err)
		}
		if e.GSet != nil {
			c.master.UpdateGTIDSet(e.GSet)
		}
	case *replication.MariadbGTIDEvent:
		if err := c.eventHandler.OnGTID(ev.Header, e); err != nil {
			return herror.Wrap(err)
		}
	case *replication.GTIDEvent:
		if err := c.eventHandler.OnGTID(ev.Header, e); err != nil {
			return herror.Wrap(err)
		}
	case *replication.RowsQueryEvent:
		if err := c.eventHandler.OnRowsQueryEvent(e); err != nil {
			return herror.Wrap(err)
		}
	case *replication.QueryEvent:
		stmts, _, err := c.parser.Parse(string(e.Query), "", "")
		if err != nil {
			// The parser does not understand all syntax.
			// For example, it won't parse [CREATE|DROP] TRIGGER statements.
			hlog.Error(ctx, "error parsing query, will skip this event query %s err %v", string(e.Query), err)
			return nil
		}
		for _, stmt := range stmts {
			switch stmt.(type) {
			case *ast.BeginStmt, *ast.SavepointStmt:
				// transaction not yet complete; checkpointing here would skip it on GTID resume
				continue
			}
			savePos = true
			nodes := parseStmt(stmt)
			_, createsSchema := stmt.(*ast.CreateDatabaseStmt)
			_, dropsSchema := stmt.(*ast.DropDatabaseStmt)
			if createsSchema || dropsSchema || len(nodes) > 0 {
				force = true
				// 已解析的 stmt 直接透传，回调方无需对同一 SQL 二次解析；
				// 表结构由 onDDL 按事件自身语义增量演进（见 alter.go），
				// 不再重载源库结构——重载会超前于旧位点待重放的历史 DML。
				if err = c.onDDL(ev.Header, pos, e, stmt); err != nil {
					return errors.Trace(err)
				}
			}
		}
		if savePos && e.GSet != nil {
			c.master.UpdateGTIDSet(e.GSet)
		}
	default:
		return nil
	}

	if savePos {
		c.master.Update(pos)
		c.master.UpdateTimestamp(ev.Header.Timestamp)

		if err := c.eventHandler.OnPosSynced(ev.Header, pos, c.master.GTIDSet(), force); err != nil {
			return errors.Trace(err)
		}
	}

	return nil
}

// missTableTTL 表结构重载确认未命中（库表确已 DROP）后的重试间隔：TTL 内直接
// 跳过不再重查源库，避免历史 binlog 大量事件反复查询；过期后重试一次重载兜底。
const missTableTTL = time.Minute

// missEntry 结构重载未命中记录：last 为确认时间，ttl 为下次重试前静默跳过的时长。
// 表确已 DROP 用 missTableTTL；源库瞬态错误（连接/查询失败）用 UnknownTableRetryPeriod
// 快速重试，避免故障期间真实存在的表的 DML 被长时间静默丢弃。
type missEntry struct {
	last time.Time
	ttl  time.Duration
}

func (c *Canal) handleRowsEvent(ctx context.Context, e *replication.BinlogEvent) error {
	ev := e.Event.(*replication.RowsEvent)

	// Caveat: table may be altered at runtime.
	schemaName := string(ev.Table.Schema)
	tableName := string(ev.Table.Table)

	c.dbLock.RLock()
	db := c.database
	c.dbLock.RUnlock()
	if db.Map == nil {
		// 结构从未加载（Dump/GetDatabase 未执行或失败）：跳过会让全部 DML 静默
		// 丢失，属初始化错误，终止同步并上报。
		hlog.Error(ctx, "handle rows event %s.%s: database structure not loaded", schemaName, tableName)
		return errors.Errorf("database structure not loaded: %s.%s", schemaName, tableName)
	}
	// 结构为空（全部库 DROP 或空快照）同样走 locateTable：源库仍存在的表经重载
	// 兜底动态补齐结构，确已 DROP 的由 miss 缓存节流跳过。
	t := c.locateTable(ctx, e.Header, schemaName, tableName)
	if t == nil {
		// 库表已 DROP（从旧位点恢复时重放到 DROP 之后的事件）或结构重载失败：
		// 跳过，位点照常推进（位点由 XID/GTID 事件推进，不依赖 RowsEvent）。
		return nil
	}

	var action Action
	switch e.Header.EventType {
	case replication.WRITE_ROWS_EVENTv1, replication.WRITE_ROWS_EVENTv2, replication.MARIADB_WRITE_ROWS_COMPRESSED_EVENT_V1:
		action = InsertAction
	case replication.DELETE_ROWS_EVENTv1, replication.DELETE_ROWS_EVENTv2, replication.MARIADB_DELETE_ROWS_COMPRESSED_EVENT_V1:
		action = DeleteAction
	case replication.UPDATE_ROWS_EVENTv1, replication.UPDATE_ROWS_EVENTv2, replication.MARIADB_UPDATE_ROWS_COMPRESSED_EVENT_V1:
		action = UpdateAction
	default:
		return errors.Errorf("%s not supported now", e.Header.EventType)
	}

	events := newRowsEvent(schemaName, t, action, ev.Rows, e.Header, ev.Table)
	return c.eventHandler.OnRow(events)
}

// locateTable 定位行事件对应的表结构。结构缺失时（DROP 后从旧位点恢复重放历史
// 事件，或结构快照过期/遗漏）先从源库重载一次结构兜底；重载仍缺失则记录 miss：
// 表确已 DROP 记长 TTL（missTableTTL），源库瞬态错误记短 TTL 快速重试，TTL 内
// 直接跳过（不打日志），避免每个事件都重查源库与刷日志。返回 nil 表示应跳过。
func (c *Canal) locateTable(ctx context.Context, header *replication.EventHeader, schemaName, tableName string) *ddl.Table {
	c.dbLock.RLock()
	s := c.database.Map[schemaName]
	var t *ddl.Table
	if s != nil {
		t = FindTable(s, tableName)
	}
	c.dbLock.RUnlock()
	if t != nil {
		return t
	}

	key := schemaName + "." + tableName
	now := time.Now()
	c.missLock.Lock()
	if e, ok := c.missTable[key]; ok && now.Sub(e.last) < e.ttl {
		c.missLock.Unlock()
		return nil
	}
	delete(c.missTable, key) // 过期即清（惰性淘汰），重载后按结果决定是否重记
	c.missLock.Unlock()

	// 重载兜底：库表可能刚被 CREATE（结构遗漏）或 ALTER（结构过期）。
	t, err := c.GetTable(c.ctx, schemaName, tableName)
	if err == nil && t != nil {
		return c.upsertTable(schemaName, t)
	}

	// 重载未命中：区分"表确已 DROP"与"源库瞬态错误"决定重试 TTL。
	ttl := missTableTTL
	if err != nil && !isTableNotExist(err) {
		// 连接/查询等瞬态错误：短 TTL 快速重试，避免真实表的 DML 被静默丢弃。
		ttl = UnknownTableRetryPeriod
		hlog.Warn(ctx, "reload table %s at pos %d failed, retry after %v: %v", key, header.LogPos, ttl, err)
	} else {
		hlog.Warn(ctx, "skip rows event %s at pos %d: structure not found after reload", key, header.LogPos)
	}
	c.missLock.Lock()
	c.missTable[key] = missEntry{last: now, ttl: ttl}
	c.missLock.Unlock()
	return nil
}

// isTableNotExist 判断错误是否由表不存在引起（MySQL 错误码 1146）；其他错误
// （连接失败、超时、权限等）视为源库瞬态错误。
func isTableNotExist(err error) bool {
	var me *gosqldriver.MySQLError
	return stderrors.As(err, &me) && me.Number == 1146
}

// upsertTable 把重载到的表结构写入内存结构（库不存在则创建），保持 Map 与
// Table 切片指向同一对象，返回最新表结构。
func (c *Canal) upsertTable(db string, t *ddl.Table) *ddl.Table {
	c.dbLock.Lock()
	defer c.dbLock.Unlock()

	s := c.database.Map[db]
	if s == nil {
		s = &ddl.Schema{Name: db, Map: make(map[string]*ddl.Table)}
		c.database.Map[db] = s
		c.database.Schema = append(c.database.Schema, s)
	}
	if old := s.Map[t.Name]; old == nil {
		s.Map[t.Name] = t
		s.Table = append(s.Table, t)
	} else {
		s.Map[t.Name] = t
		for i := range s.Table {
			if s.Table[i] == old {
				s.Table[i] = t
				break
			}
		}
	}
	return t
}

// removeTable 从内存 schema 删除表结构（存在则删除）。
func (c *Canal) removeTable(schema, table string) {
	c.dbLock.Lock()
	defer c.dbLock.Unlock()
	s := c.database.Map[schema]
	if s == nil {
		return
	}
	if t := s.Map[table]; t != nil {
		delete(s.Map, table)
		for i := range s.Table {
			if s.Table[i] == t {
				s.Table = append(s.Table[:i], s.Table[i+1:]...)
				break
			}
		}
	}
}

// alterStructure 解析内存表的最新 CREATE TABLE 快照，在 AST 上应用增量变更
// （apply 返回是否有变化），重建 ddl.Table 并写回内存 schema。快照缺失（表未
// 经历 CREATE TABLE 事件或 dump 未携带结构）时返回 nil 跳过：结构与快照同源，
// 恢复路径（ReadLogDatabase）亦从快照重建，语义一致。
func (c *Canal) alterStructure(schema, table string, apply func(stmt *ast.CreateTableStmt) bool) *ddl.Table {
	c.dbLock.RLock()
	var old *ddl.Table
	if s := c.database.Map[schema]; s != nil {
		old = s.Map[table]
	}
	c.dbLock.RUnlock()
	if old == nil || old.CreateSql == "" || c.parser == nil {
		return old
	}
	stmts, _, err := c.parser.Parse(old.CreateSql, "", "")
	if err != nil {
		// 快照解析失败降级保留旧结构：onDDL 亦被测试直接调用（c.ctx 可能为 nil），
		// hlog 需要非 nil 上下文。
		hlog.Warn(hlog.NewContext(), "alterStructure parse %s.%s create sql failed: %v", schema, table, err)
		return old
	}
	stmt, ok := stmts[0].(*ast.CreateTableStmt)
	if !ok || stmt == nil {
		return old
	}
	if !apply(stmt) {
		return old
	}
	updated := ParseTable(table, []ast.StmtNode{stmt})
	if updated == nil {
		return old
	}
	c.upsertTable(schema, updated)
	if updated.Name != table {
		// ALTER TABLE ... RENAME TO：重建后的表以新名入册，清理旧名映射。
		c.removeTable(schema, table)
	}
	return updated
}

func (c *Canal) FlushBinlog(ctx context.Context) error {
	_, err := c.Execute(ctx, "FLUSH BINARY LOGS")
	return errors.Trace(err)
}

func (c *Canal) onDDL(ev *replication.EventHeader, pos mysql.Position, e *replication.QueryEvent, stmt ast.StmtNode) error {
	switch node := stmt.(type) {
	case *ast.CreateDatabaseStmt:
		c.dbLock.Lock()
		if _, ok := c.database.Map[node.Name.O]; !ok {
			s := &ddl.Schema{Name: node.Name.O, Map: make(map[string]*ddl.Table)}
			c.database.Map[node.Name.O] = s
			c.database.Schema = append(c.database.Schema, s)
		}
		c.dbLock.Unlock()

		if !c.FilterSchema(node.Name.O) {
			return nil
		}
		return c.eventHandler.OnDDL(ev, pos, e, &ddl.Row{
			Action:     ddl.ActionCreateSchema,
			SchemaName: node.Name.O,
		})
	case *ast.DropDatabaseStmt:
		c.dbLock.Lock()
		delete(c.database.Map, node.Name.O)
		c.database.Schema = make([]*ddl.Schema, 0)
		for _, s := range c.database.Map {
			c.database.Schema = append(c.database.Schema, s)
		}
		c.dbLock.Unlock()

		if !c.FilterSchema(node.Name.O) {
			return nil
		}
		return c.eventHandler.OnDDL(ev, pos, e, &ddl.Row{
			Action:     ddl.ActionDropSchema,
			SchemaName: node.Name.O,
		})
	case *ast.CreateTableStmt:
		schema := node.Table.Schema.O
		if schema == "" {
			schema = string(e.Schema)
		}
		c.dbLock.Lock()
		s := c.database.Map[schema]
		if s == nil {
			s = &ddl.Schema{Name: schema, Map: make(map[string]*ddl.Table)}
			c.database.Map[schema] = s
			c.database.Schema = append(c.database.Schema, s)
		}
		// 结构插入以 DDL 事件为准：dump 快照之外的运行期建表亦经此路径建立。
		if s.Map[node.Table.Name.O] == nil {
			if table := ParseTable(node.Table.Name.O, []ast.StmtNode{node}); table != nil {
				s.Map[node.Table.Name.O] = table
				s.Table = append(s.Table, table)
			}
		}
		c.dbLock.Unlock()

		if !c.FilterSchema(schema) || !c.FilterTable(node.Table.Name.O) {
			return nil
		}

		return c.eventHandler.OnDDL(ev, pos, e, &ddl.Row{
			Action:      ddl.ActionCreateTable,
			SchemaName:  schema,
			CreateTable: ParseCreateTable([]ast.StmtNode{node}),
		})
	case *ast.DropTableStmt:

		for _, table := range node.Tables {
			schema := table.Schema.O
			if schema == "" {
				schema = string(e.Schema)
			}

			c.removeTable(schema, table.Name.O)

			if !c.FilterSchema(schema) || !c.FilterTable(table.Name.O) {
				continue
			}

			if err := c.eventHandler.OnDDL(ev, pos, e, &ddl.Row{
				Action:     ddl.ActionDropTable,
				SchemaName: schema,
				DropTable:  &ddl.DropTable{TableName: table.Name.O},
			}); err != nil {
				return err
			}
		}
		return nil
	case *ast.RenameTableStmt:
		for _, table := range node.TableToTables {
			schema := table.OldTable.Schema.O
			if schema == "" {
				schema = string(e.Schema)
			}
			oldName := table.OldTable.Name.O
			newName := table.NewTable.Name.O

			// 内存结构与 CreateSql 快照中的表名同步更新（消费端以快照恢复结构）。
			c.renameStructure(schema, oldName, newName)

			// 落日志条件只与 rename 后的过滤结果对齐：后续 DML 按 newName 过滤，
			// DDL 落日志必须与之一致，避免「DML 同步而 Doris 无表」的错位。
			if !c.FilterSchema(schema) || !c.FilterTable(newName) {
				continue
			}
			if c.FilterTable(oldName) {
				// 新旧表名都在同步范围：落 RenameTable，消费端原地改名。
				if err := c.eventHandler.OnDDL(ev, pos, e, &ddl.Row{
					Action:     ddl.ActionRenameTable,
					SchemaName: schema,
					RenameTable: &ddl.RenameTable{
						OldTableName: oldName,
						NewTableName: table.NewTable.Name.O,
					},
				}); err != nil {
					return err
				}
				continue
			}
			// 表从排除范围 rename 进同步范围：Doris 侧无旧表，rename 无法执行，
			// 改为落 CreateTable（重命名后的完整结构）建表，后续 DML 才能正常同步。
			// 内存结构已在 renameStructure 中更新为 newName，从 CreateSql 重新解析
			// 生成独立对象，与后续 DDL 演进不共享引用。
			c.dbLock.Lock()
			s := c.database.Map[schema]
			var tbl *ddl.Table
			if s != nil {
				tbl = s.Map[newName]
			}
			c.dbLock.Unlock()
			if tbl == nil || tbl.CreateSql == "" {
				continue
			}
			stmts, _, err := c.parser.Parse(tbl.CreateSql, "", "")
			if err != nil {
				continue
			}
			create := ParseCreateTable(stmts)
			if create == nil {
				continue
			}
			if err := c.eventHandler.OnDDL(ev, pos, e, &ddl.Row{
				Action:      ddl.ActionCreateTable,
				SchemaName:  schema,
				CreateTable: create,
			}); err != nil {
				return err
			}
		}
		return nil
	case *ast.TruncateTableStmt:
		schema := node.Table.Schema.O
		if schema == "" {
			schema = string(e.Schema)
		}

		if !c.FilterSchema(schema) || !c.FilterTable(node.Table.Name.O) {
			return nil
		}

		return c.eventHandler.OnDDL(ev, pos, e, &ddl.Row{
			Action:     ddl.ActionTruncate,
			SchemaName: schema,
			Truncate:   &ddl.Truncate{TableName: node.Table.Name.O},
		})
	case *ast.CreateIndexStmt:
		schema := node.Table.Schema.O
		if schema == "" {
			schema = string(e.Schema)
		}

		// 内存结构增量维护：CREATE INDEX 等价于 ALTER TABLE ADD INDEX。
		// Action 枚举暂无索引创建操作，不落日志。
		c.alterStructure(schema, node.Table.Name.O, func(stmt *ast.CreateTableStmt) bool {
			return applyCreateIndex(stmt, node)
		})
	case *ast.DropIndexStmt:
		schema := node.Table.Schema.O
		if schema == "" {
			schema = string(e.Schema)
		}
		// 内存结构增量维护（与 ALTER TABLE DROP INDEX 等价）。
		c.alterStructure(schema, node.Table.Name.O, func(stmt *ast.CreateTableStmt) bool {
			return applyDropIndex(stmt, node.IndexName)
		})

		if !c.FilterSchema(schema) || !c.FilterTable(node.Table.Name.O) {
			return nil
		}
		return c.eventHandler.OnDDL(ev, pos, e, &ddl.Row{
			Action:     ddl.ActionDropIndex,
			SchemaName: schema,
			DropIndex:  &ddl.DropIndex{TableName: node.Table.Name.O, IndexName: node.IndexName},
		})
	case *ast.AlterTableStmt:
		schema := node.Table.Schema.O
		if schema == "" {
			schema = string(e.Schema)
		}

		// 内存结构按 spec 增量演进：从旧位点恢复时 binlog 中的 DDL 按序重放，
		// 结构始终与事件时刻的源库结构一致，不会像 GetTable 重载那样超前于
		// 待重放的历史 DML。ALTER 后的完整建表 SQL 取自重建结果，消费端据此
		// 更新表结构快照。
		table := c.alterStructure(schema, node.Table.Name.O, func(stmt *ast.CreateTableStmt) bool {
			changed := false
			for _, spec := range node.Specs {
				changed = applyAlterSpec(stmt, spec) || changed
			}
			return changed
		})
		createSql := ""
		if table != nil {
			createSql = table.CreateSql
		}
		for _, spec := range node.Specs {
			for _, row := range alterTableLogRows(schema, node.Table.Name.O, spec) {
				row.AlterTable.CreateSql = createSql
				if !c.FilterSchema(schema) || !c.FilterTable(node.Table.Name.O) {
					continue
				}

				if err := c.eventHandler.OnDDL(ev, pos, e, row); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return nil
}

// renameStructure 把内存表的表名与 CreateSql 快照中的表名同步更新为 newName
// （消费端以快照恢复结构，表名必须一致）。旧名映射移除，新名入册。
func (c *Canal) renameStructure(schema, oldName, newName string) {
	c.dbLock.Lock()
	defer c.dbLock.Unlock()
	s := c.database.Map[schema]
	if s == nil {
		return
	}
	t := s.Map[oldName]
	if t == nil {
		return
	}
	if t.CreateSql != "" && c.parser != nil {
		if stmts, _, err := c.parser.Parse(t.CreateSql, "", ""); err == nil {
			if stmt, ok := stmts[0].(*ast.CreateTableStmt); ok && stmt != nil {
				stmt.Table.Name.O = newName
				stmt.Table.Name.L = strings.ToLower(newName)
				t.CreateSql = restoreSQL(stmt)
			}
		}
	}
	t.Name = newName
	s.Map[newName] = t
	delete(s.Map, oldName)
}
