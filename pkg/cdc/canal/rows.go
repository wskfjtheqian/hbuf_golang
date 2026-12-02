package canal

import (
	"fmt"

	"github.com/go-mysql-org/go-mysql/replication"
	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/ddl"
)

type Action string

const (
	UpdateAction Action = "update"
	InsertAction Action = "insert"
	DeleteAction Action = "delete"
)

// RowsEvent is the event for row replication.
type RowsEvent struct {
	Table  *ddl.Table
	Action Action
	// changed row list
	// binlog has three update event version, v0, v1 and v2.
	// for v1 and v2, the rows number must be even.
	// Two rows for one event, format is [before update row, after update row]
	// for update v0, only one row for a event, and we don't support this version.
	Rows [][]any
	// Header can be used to inspect the event
	Header *replication.EventHeader

	// TableMeta 是 binlog 自带的权威表元数据（来自 TableMapEvent），与可能滞后的
	// canal 表缓存 *schema.Table 无关。它随每个 RowsEvent 从 binlog 解析而来，
	// 是「跟着 binlog 元数据走」的关键：即使源表 DDL 后缓存未刷新，这里也始终是
	// 当前事件发生那一刻的正确列名与列类型。
	//
	// ColumnNames 仅在 MySQL 8.0.1+/MariaDB 10.5+ 且 binlog_row_metadata=FULL
	// 时非空；为空时上层回退使用 schema.Table 缓存的列名。
	ColumnNames []string
	ColumnTypes []byte
	ColumnMetas []uint16
	ColumnCount int
}

func newRowsEvent(table *ddl.Table, action Action, rows [][]any, header *replication.EventHeader, tableMeta *replication.TableMapEvent) *RowsEvent {
	e := new(RowsEvent)

	e.Table = table
	e.Action = action
	e.Rows = rows
	e.Header = header

	if tableMeta != nil {
		e.ColumnNames = tableMeta.ColumnNameString()
		e.ColumnTypes = tableMeta.ColumnType
		e.ColumnMetas = tableMeta.ColumnMeta
		e.ColumnCount = int(tableMeta.ColumnCount)
	}

	e.handleUnsigned()

	return e
}

const maxMediumintUnsigned int32 = 16777215

func (r *RowsEvent) handleUnsigned() {
	// Handle Unsigned Columns here, for binlog replication, we can't know the integer is unsigned or not,
	// so we use int type but this may cause overflow outside sometimes, so we must convert to the really .
	// unsigned type
	if len(r.Table.UnsignedColumns) == 0 {
		return
	}

	for i := 0; i < len(r.Rows); i++ {
		for _, columnIdx := range r.Table.UnsignedColumns {
			// When Canal.delay is big, after call Canal.StartFromGTID(),
			// we will get the newest table schema (for example, after DDL "alter table add column xxx unsigned..."),
			// but the binlog data can be very old (before DDL "alter table add column xxx unsigned..."),
			// results in max(columnIdx) >= len(r.Rows[i]), then r.Rows[i][columnIdx] panic.
			if columnIdx >= len(r.Rows[i]) {
				continue
			}
			switch value := r.Rows[i][columnIdx].(type) {
			case int8:
				r.Rows[i][columnIdx] = uint8(value)
			case int16:
				r.Rows[i][columnIdx] = uint16(value)
			case int32:
				// problem with mediumint is that it's a 3-byte type. There is no compatible golang type to match that.
				// So to convert from negative to positive we'd need to convert the value manually
				if value < 0 && r.Table.Columns[columnIdx].Type == ddl.TYPE_MEDIUM_INT {
					r.Rows[i][columnIdx] = uint32(maxMediumintUnsigned + value + 1)
				} else {
					r.Rows[i][columnIdx] = uint32(value)
				}
			case int64:
				r.Rows[i][columnIdx] = uint64(value)
			case int:
				r.Rows[i][columnIdx] = uint(value)
			default:
				// nothing to do
			}
		}
	}
}

// String implements fmt.Stringer interface.
func (r *RowsEvent) String() string {
	var tableName ddl.TableName
	if r.Table != nil {
		tableName = r.Table.Name
	}
	return fmt.Sprintf("%s %s %v", r.Action, tableName, r.Rows)
}
