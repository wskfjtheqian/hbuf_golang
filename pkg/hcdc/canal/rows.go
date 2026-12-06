package canal

import (
	"fmt"

	"github.com/go-mysql-org/go-mysql/replication"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
)

type Action string

const (
	UpdateAction Action = "update"
	InsertAction Action = "insert"
	DeleteAction Action = "delete"
)

// RowsEvent is the event for row replication.
type RowsEvent struct {
	Table       *ddl.Table
	Schema      string
	Action      Action
	Rows        [][]any
	Header      *replication.EventHeader
	ColumnNames []string
}

func newRowsEvent(schema string, table *ddl.Table, action Action, rows [][]any, header *replication.EventHeader, tableMeta *replication.TableMapEvent) *RowsEvent {
	e := new(RowsEvent)

	e.Table = table
	e.Schema = schema
	e.Action = action
	e.Rows = rows
	e.Header = header

	if tableMeta != nil {
		e.ColumnNames = tableMeta.ColumnNameString()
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
			if int(columnIdx) >= len(r.Rows[i]) {
				continue
			}
			switch value := r.Rows[i][int(columnIdx)].(type) {
			case int8:
				r.Rows[i][int(columnIdx)] = uint8(value)
			case int16:
				r.Rows[i][int(columnIdx)] = uint16(value)
			case int32:
				// problem with mediumint is that it's a 3-byte type. There is no compatible golang type to match that.
				// So to convert from negative to positive we'd need to convert the value manually
				if value < 0 && r.Table.Columns[int(columnIdx)].Type == ddl.FieldTypeMediumInt {
					r.Rows[i][int(columnIdx)] = uint32(maxMediumintUnsigned + value + 1)
				} else {
					r.Rows[i][int(columnIdx)] = uint32(value)
				}
			case int64:
				r.Rows[i][int(columnIdx)] = uint64(value)
			case int:
				r.Rows[i][int(columnIdx)] = uint(value)
			default:
				// nothing to do
			}
		}
	}
}

// String implements fmt.Stringer interface.
func (r *RowsEvent) String() string {
	var tableName string
	if r.Table != nil {
		tableName = r.Table.Name
	}
	return fmt.Sprintf("%s %s %v", r.Action, tableName, r.Rows)
}

// Columns 返回列名列表：优先 binlog 自带的权威列名（ColumnNames），
// 为空时回退使用 canal 表缓存的列名。
func (r *RowsEvent) Columns() []string {
	if len(r.ColumnNames) > 0 {
		return r.ColumnNames
	}
	if r.Table == nil {
		return nil
	}
	columns := make([]string, 0, len(r.Table.Columns))
	for _, col := range r.Table.Columns {
		columns = append(columns, col.Name)
	}
	return columns
}
