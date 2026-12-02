package canal

import (
	"reflect"

	"github.com/go-mysql-org/go-mysql/mysql"
	"github.com/go-mysql-org/go-mysql/replication"
	"github.com/pingcap/tidb/pkg/parser/ast"
	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/hbuf/log"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

type LogEvent struct {
	LogDir  string
	logFile *log.LogFile
}

func NewLogEvent() *LogEvent {
	return &LogEvent{
		logFile: &log.LogFile{
			Rows: make([]log.LogRow, 0),
		},
	}
}

func (h *LogEvent) OnRotate(header *replication.EventHeader, rotateEvent *replication.RotateEvent) error {
	hlog.Debug(hlog.NewContext(), "OnRotate %s", string(rotateEvent.NextLogName))
	return nil
}

func (h *LogEvent) OnTableChanged(header *replication.EventHeader, schema string, table string) error {
	hlog.Debug(hlog.NewContext(), "OnTableChanged %s %s", schema, table)
	return nil
}

func (h *LogEvent) OnDDL(header *replication.EventHeader, nextPos mysql.Position, queryEvent *replication.QueryEvent, stmt ast.StmtNode) error {
	switch node := stmt.(type) {
	case *ast.CreateDatabaseStmt:
		h.logFile.Rows = append(h.logFile.Rows, log.LogRow{
			Action:     log.ActionCreateSchema,
			SchemaName: node.Name.O,
		})
	case *ast.CreateTableStmt:
		statement, err := logAstNode(reflect.ValueOf(node))
		if err != nil {
			return err
		}
		schema := node.Table.Schema.O
		if schema == "" {
			schema = string(queryEvent.Schema)
		}
		h.logFile.Rows = append(h.logFile.Rows, log.LogRow{
			Action:     log.ActionCreateTable,
			SchemaName: schema,
			CreateTable: &log.LogCreateTable{
				TableName: node.Table.Name.O,
				Statement: statement,
			},
		})
	case *ast.RenameTableStmt:
		for _, table := range node.TableToTables {
			schema := table.OldTable.Schema.O
			if schema == "" {
				schema = string(queryEvent.Schema)
			}
			h.logFile.Rows = append(h.logFile.Rows, log.LogRow{
				Action:     log.ActionCreateTable,
				SchemaName: schema,
				RenameTable: &log.LogRenameTable{
					OldTableName: table.OldTable.Name.O,
					NewTableName: table.NewTable.Name.O,
				},
			})
		}
	case *ast.TruncateTableStmt:
		schema := node.Table.Schema.O
		if schema == "" {
			schema = string(queryEvent.Schema)
		}
		h.logFile.Rows = append(h.logFile.Rows, log.LogRow{
			Action:     log.ActionCreateTable,
			SchemaName: schema,
			Truncate: &log.LogTruncate{
				TableName: node.Table.Name.O,
			},
		})
	case *ast.CreateIndexStmt:
	case *ast.DropIndexStmt:
	case *ast.AlterTableStmt:
		statement, err := logAstNode(reflect.ValueOf(node))
		if err != nil {
			return err
		}
		schema := node.Table.Schema.O
		if schema == "" {
			schema = string(queryEvent.Schema)
		}
		h.logFile.Rows = append(h.logFile.Rows, log.LogRow{
			Action:     log.ActionAlterTable,
			SchemaName: schema,
			AlterTable: &log.LogAlterTable{
				TableName: node.Table.Name.O,

				Statement: statement,
			},
		})

	}

	hlog.Debug(hlog.NewContext(), "OnDDL %s %T", nextPos.String(), stmt)
	return nil
}

func (h *LogEvent) OnXID(header *replication.EventHeader, nextPos mysql.Position) error {
	hlog.Debug(hlog.NewContext(), "OnXID %s", nextPos.String())
	return nil
}

func (h *LogEvent) OnGTID(header *replication.EventHeader, gtidEvent mysql.BinlogGTIDEvent) error {
	next, err := gtidEvent.GTIDNext()
	if err != nil {
		return err
	}
	hlog.Debug(hlog.NewContext(), "OnGTID %s", next.String())
	return nil
}

func (h *LogEvent) OnPosSynced(header *replication.EventHeader, pos mysql.Position, set mysql.GTIDSet, force bool) error {
	h.logFile.Rows = append(h.logFile.Rows, log.LogRow{
		Action: log.ActionPosSynced,
		PosSynced: &log.LogPosSynced{
			Pos: set.String(),
		},
	})
	return nil
}

func (h *LogEvent) OnRowsQueryEvent(e *replication.RowsQueryEvent) error {
	hlog.Debug(hlog.NewContext(), "OnRowsQueryEvent %s", string(e.Query))
	return nil
}

func (h *LogEvent) OnTableNotFound(header *replication.EventHeader, event *replication.RowsEvent) error {
	hlog.Debug(hlog.NewContext(), "OnTableNotFound %s %s", event.Table.Schema, event.Table.Table)
	return nil
}

func (h *LogEvent) String() string {
	return "BinLog"
}

func (h *LogEvent) OnRow(event *RowsEvent) error {
	hlog.Debug(hlog.NewContext(), "OnRow event: %s", event.String())
	return nil
}
