package canal

import (
	"context"
	"fmt"

	"github.com/go-mysql-org/go-mysql/replication"
	"github.com/go-mysql-org/go-mysql/utils"
	"github.com/pingcap/errors"
	"github.com/pingcap/tidb/pkg/parser/ast"
	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

func (c *Canal) run(ctx context.Context) error {
	defer func() {
		c.cancel()
	}()

	c.master.UpdateTimestamp(ctx, uint32(utils.Now().Unix()))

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
			c.master.UpdateGTIDSet(ctx, e.GSet)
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
			for _, node := range nodes {
				if node.db == "" {
					node.db = string(e.Schema)
				}
				if err = c.updateTable(ev.Header, node.db, node.table); err != nil {
					return errors.Trace(err)
				}
			}
			_, createsSchema := stmt.(*ast.CreateDatabaseStmt)
			if createsSchema || len(nodes) > 0 {
				force = true
				// 已解析的 stmt 直接透传，回调方无需对同一 SQL 二次解析。
				if err = c.eventHandler.OnDDL(ev.Header, pos, e, stmt); err != nil {
					return errors.Trace(err)
				}
			}
		}
		if savePos && e.GSet != nil {
			c.master.UpdateGTIDSet(ctx, e.GSet)
		}
	default:
		return nil
	}

	if savePos {
		c.master.Update(ctx, pos)
		c.master.UpdateTimestamp(ctx, ev.Header.Timestamp)

		if err := c.eventHandler.OnPosSynced(ev.Header, pos, c.master.GTIDSet(), force); err != nil {
			return errors.Trace(err)
		}
	}

	return nil
}

func (c *Canal) handleRowsEvent(ctx context.Context, e *replication.BinlogEvent) error {
	ev := e.Event.(*replication.RowsEvent)

	// Caveat: table may be altered at runtime.
	schemaName := string(ev.Table.Schema)
	tableName := string(ev.Table.Table)

	data := c.database.Load()
	if data == nil {
		return errors.New("database is nil")
	}
	s, ok := (*data).Index[ddl.SchemaName(schemaName)]
	if !ok {
		return errors.New("schema not found")
	}
	t, ok := s.Index[ddl.TableName(tableName)]
	if !ok {
		return errors.New("table not found")
	}

	//t, err := c.database.(ctx, schemaName, tableName)
	//if err != nil {
	//	cause := errors.Cause(err)
	//	// ignore errors below
	//	if cause == ErrExcludedTable || cause == schema.ErrMissingTableMeta {
	//		return nil
	//	}
	//	// Allow handler to decide what to do when table is missing.
	//	if cause == schema.ErrTableNotExist {
	//		return c.eventHandler.OnTableNotFound(e.Header, ev)
	//	}
	//	return err
	//}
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
	events := newRowsEvent(t, action, ev.Rows, e.Header, ev.Table)
	return c.eventHandler.OnRow(events)
}

//func (c *Canal) FlushBinlog() error {
//	_, err := c.Execute("FLUSH BINARY LOGS")
//	return errors.Trace(err)
//}
