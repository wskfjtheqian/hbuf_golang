package log

import (
	"github.com/wskfjtheqian/hbuf_golang/pkg/hbuf"
	"reflect"
	"unsafe"
)

var logFileDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var logFile LogFile
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&logFile), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewListDescriptor[LogRow](unsafe.Offsetof(logFile.Rows), hbuf.NewRefDescriptor(&LogRow{}, 0, false), false),
	})
})

type LogFile struct {
	Rows []LogRow `json:"rows,omitempty" hbuf:"1"` //
}

func (g *LogFile) Descriptors() hbuf.Descriptor {
	return logFileDescriptor.Desc()
}

func (g *LogFile) GetRows() []LogRow {
	return g.Rows
}

func (g *LogFile) SetRows(val []LogRow) {
	g.Rows = val
}

var logRowDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var logRow LogRow
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&logRow), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewInt32Descriptor(unsafe.Offsetof(logRow.Action), false),
		2: hbuf.NewStringDescriptor(unsafe.Offsetof(logRow.SchemaName), false),
		3: hbuf.NewRefDescriptor(&LogRenameTable{}, unsafe.Offsetof(logRow.RenameTable), true),
		4: hbuf.NewRefDescriptor(&LogPosSynced{}, unsafe.Offsetof(logRow.PosSynced), true),
		5: hbuf.NewRefDescriptor(&LogTruncate{}, unsafe.Offsetof(logRow.Truncate), true),
		6: hbuf.NewRefDescriptor(&LogAlterTable{}, unsafe.Offsetof(logRow.AlterTable), true),
		7: hbuf.NewRefDescriptor(&LogCreateTable{}, unsafe.Offsetof(logRow.CreateTable), true),
	})
})

type LogRow struct {
	Action      Action          `json:"action,omitempty" hbuf:"1"`       //
	SchemaName  string          `json:"schema_name,omitempty" hbuf:"2"`  //
	RenameTable *LogRenameTable `json:"rename_table,omitempty" hbuf:"3"` //
	PosSynced   *LogPosSynced   `json:"pos_synced,omitempty" hbuf:"4"`   //
	Truncate    *LogTruncate    `json:"truncate,omitempty" hbuf:"5"`     //
	AlterTable  *LogAlterTable  `json:"alter_table,omitempty" hbuf:"6"`  //
	CreateTable *LogCreateTable `json:"create_table,omitempty" hbuf:"7"` //
}

func (g *LogRow) Descriptors() hbuf.Descriptor {
	return logRowDescriptor.Desc()
}

func (g *LogRow) GetAction() Action {
	return g.Action
}

func (g *LogRow) SetAction(val Action) {
	g.Action = val
}

func (g *LogRow) GetSchemaName() string {
	return g.SchemaName
}

func (g *LogRow) SetSchemaName(val string) {
	g.SchemaName = val
}

func (g *LogRow) GetRenameTable() LogRenameTable {
	if nil == g.RenameTable {
		return LogRenameTable{}
	}
	return *g.RenameTable
}

func (g *LogRow) SetRenameTable(val LogRenameTable) {
	g.RenameTable = &val
}

func (g *LogRow) GetPosSynced() LogPosSynced {
	if nil == g.PosSynced {
		return LogPosSynced{}
	}
	return *g.PosSynced
}

func (g *LogRow) SetPosSynced(val LogPosSynced) {
	g.PosSynced = &val
}

func (g *LogRow) GetTruncate() LogTruncate {
	if nil == g.Truncate {
		return LogTruncate{}
	}
	return *g.Truncate
}

func (g *LogRow) SetTruncate(val LogTruncate) {
	g.Truncate = &val
}

func (g *LogRow) GetAlterTable() LogAlterTable {
	if nil == g.AlterTable {
		return LogAlterTable{}
	}
	return *g.AlterTable
}

func (g *LogRow) SetAlterTable(val LogAlterTable) {
	g.AlterTable = &val
}

func (g *LogRow) GetCreateTable() LogCreateTable {
	if nil == g.CreateTable {
		return LogCreateTable{}
	}
	return *g.CreateTable
}

func (g *LogRow) SetCreateTable(val LogCreateTable) {
	g.CreateTable = &val
}

var logCreateTableDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var logCreateTable LogCreateTable
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&logCreateTable), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(logCreateTable.TableName), false),
	})
})

type LogCreateTable struct {
	TableName string `json:"table_name,omitempty" hbuf:"1"` //
}

func (g *LogCreateTable) Descriptors() hbuf.Descriptor {
	return logCreateTableDescriptor.Desc()
}

func (g *LogCreateTable) GetTableName() string {
	return g.TableName
}

func (g *LogCreateTable) SetTableName(val string) {
	g.TableName = val
}

var logRenameTableDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var logRenameTable LogRenameTable
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&logRenameTable), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(logRenameTable.OldTableName), false),
		2: hbuf.NewStringDescriptor(unsafe.Offsetof(logRenameTable.NewTableName), false),
	})
})

type LogRenameTable struct {
	OldTableName string `json:"old_table_name,omitempty" hbuf:"1"` //
	NewTableName string `json:"new_table_name,omitempty" hbuf:"2"` //
}

func (g *LogRenameTable) Descriptors() hbuf.Descriptor {
	return logRenameTableDescriptor.Desc()
}

func (g *LogRenameTable) GetOldTableName() string {
	return g.OldTableName
}

func (g *LogRenameTable) SetOldTableName(val string) {
	g.OldTableName = val
}

func (g *LogRenameTable) GetNewTableName() string {
	return g.NewTableName
}

func (g *LogRenameTable) SetNewTableName(val string) {
	g.NewTableName = val
}

var logTruncateDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var logTruncate LogTruncate
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&logTruncate), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(logTruncate.TableName), false),
	})
})

type LogTruncate struct {
	TableName string `json:"table_name,omitempty" hbuf:"1"` //
}

func (g *LogTruncate) Descriptors() hbuf.Descriptor {
	return logTruncateDescriptor.Desc()
}

func (g *LogTruncate) GetTableName() string {
	return g.TableName
}

func (g *LogTruncate) SetTableName(val string) {
	g.TableName = val
}

var logPosSyncedDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var logPosSynced LogPosSynced
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&logPosSynced), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(logPosSynced.Pos), false),
	})
})

type LogPosSynced struct {
	Pos string `json:"pos,omitempty" hbuf:"1"` //
}

func (g *LogPosSynced) Descriptors() hbuf.Descriptor {
	return logPosSyncedDescriptor.Desc()
}

func (g *LogPosSynced) GetPos() string {
	return g.Pos
}

func (g *LogPosSynced) SetPos(val string) {
	g.Pos = val
}

var logAlterTableDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var logAlterTable LogAlterTable
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&logAlterTable), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(logAlterTable.TableName), false),
		2: hbuf.NewInt32Descriptor(unsafe.Offsetof(logAlterTable.Action), false),
		3: hbuf.NewRefDescriptor(&LogTableColumn{}, unsafe.Offsetof(logAlterTable.Column), false),
	})
})

type LogAlterTable struct {
	TableName string         `json:"table_name,omitempty" hbuf:"1"` //
	Action    AlterAction    `json:"action,omitempty" hbuf:"2"`     //
	Column    LogTableColumn `json:"column,omitempty" hbuf:"3"`     //
}

func (g *LogAlterTable) Descriptors() hbuf.Descriptor {
	return logAlterTableDescriptor.Desc()
}

func (g *LogAlterTable) GetTableName() string {
	return g.TableName
}

func (g *LogAlterTable) SetTableName(val string) {
	g.TableName = val
}

func (g *LogAlterTable) GetAction() AlterAction {
	return g.Action
}

func (g *LogAlterTable) SetAction(val AlterAction) {
	g.Action = val
}

func (g *LogAlterTable) GetColumn() LogTableColumn {
	return g.Column
}

func (g *LogAlterTable) SetColumn(val LogTableColumn) {
	g.Column = val
}

var logTableColumnDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var logTableColumn LogTableColumn
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&logTableColumn), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewStringDescriptor(unsafe.Offsetof(logTableColumn.Name), false),
		2: hbuf.NewStringDescriptor(unsafe.Offsetof(logTableColumn.Type), false),
		3: hbuf.NewStringDescriptor(unsafe.Offsetof(logTableColumn.Ag), false),
		4: hbuf.NewBoolDescriptor(unsafe.Offsetof(logTableColumn.Nullable), false),
		5: hbuf.NewRefDescriptor(&LogColumnDefault{}, unsafe.Offsetof(logTableColumn.Default), true),
		6: hbuf.NewStringDescriptor(unsafe.Offsetof(logTableColumn.Comment), true),
	})
})

type LogTableColumn struct {
	Name     string            `json:"name,omitempty" hbuf:"1"`     //
	Type     string            `json:"type,omitempty" hbuf:"2"`     //
	Ag       string            `json:"ag,omitempty" hbuf:"3"`       //
	Nullable bool              `json:"nullable,omitempty" hbuf:"4"` //
	Default  *LogColumnDefault `json:"default,omitempty" hbuf:"5"`  //
	Comment  *string           `json:"comment,omitempty" hbuf:"6"`  //
}

func (g *LogTableColumn) Descriptors() hbuf.Descriptor {
	return logTableColumnDescriptor.Desc()
}

func (g *LogTableColumn) GetName() string {
	return g.Name
}

func (g *LogTableColumn) SetName(val string) {
	g.Name = val
}

func (g *LogTableColumn) GetType() string {
	return g.Type
}

func (g *LogTableColumn) SetType(val string) {
	g.Type = val
}

func (g *LogTableColumn) GetAg() string {
	return g.Ag
}

func (g *LogTableColumn) SetAg(val string) {
	g.Ag = val
}

func (g *LogTableColumn) GetNullable() bool {
	return g.Nullable
}

func (g *LogTableColumn) SetNullable(val bool) {
	g.Nullable = val
}

func (g *LogTableColumn) GetDefault() LogColumnDefault {
	if nil == g.Default {
		return LogColumnDefault{}
	}
	return *g.Default
}

func (g *LogTableColumn) SetDefault(val LogColumnDefault) {
	g.Default = &val
}

func (g *LogTableColumn) GetComment() string {
	if nil == g.Comment {
		return ""
	}
	return *g.Comment
}

func (g *LogTableColumn) SetComment(val string) {
	g.Comment = &val
}

var logColumnArgsDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var logColumnArgs LogColumnArgs
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&logColumnArgs), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewInt16Descriptor(unsafe.Offsetof(logColumnArgs.TypeCode), false),
		2: hbuf.NewInt32Descriptor(unsafe.Offsetof(logColumnArgs.Length), true),
		3: hbuf.NewInt32Descriptor(unsafe.Offsetof(logColumnArgs.Scale), true),
		4: hbuf.NewUint32Descriptor(unsafe.Offsetof(logColumnArgs.Flags), false),
		5: hbuf.NewStringDescriptor(unsafe.Offsetof(logColumnArgs.Charset), false),
		6: hbuf.NewStringDescriptor(unsafe.Offsetof(logColumnArgs.Collation), false),
	})
})

type LogColumnArgs struct {
	TypeCode  int16  `json:"type_code,omitempty" hbuf:"1"` //
	Length    *int32 `json:"length,omitempty" hbuf:"2"`    //长度或总精度，nil 表示省略。
	Scale     *int32 `json:"scale,omitempty" hbuf:"3"`     //小数位数或小数秒精度，nil 表示省略。
	Flags     uint32 `json:"flags,omitempty" hbuf:"4"`     //
	Charset   string `json:"charset,omitempty" hbuf:"5"`   //
	Collation string `json:"collation,omitempty" hbuf:"6"` //
}

func (g *LogColumnArgs) Descriptors() hbuf.Descriptor {
	return logColumnArgsDescriptor.Desc()
}

func (g *LogColumnArgs) GetTypeCode() int16 {
	return g.TypeCode
}

func (g *LogColumnArgs) SetTypeCode(val int16) {
	g.TypeCode = val
}

// GetLength Get 长度或总精度，nil 表示省略。
func (g *LogColumnArgs) GetLength() int32 {
	if nil == g.Length {
		return int32(0)
	}
	return *g.Length
}

// SetLength Set 长度或总精度，nil 表示省略。
func (g *LogColumnArgs) SetLength(val int32) {
	g.Length = &val
}

// GetScale Get 小数位数或小数秒精度，nil 表示省略。
func (g *LogColumnArgs) GetScale() int32 {
	if nil == g.Scale {
		return int32(0)
	}
	return *g.Scale
}

// SetScale Set 小数位数或小数秒精度，nil 表示省略。
func (g *LogColumnArgs) SetScale(val int32) {
	g.Scale = &val
}

func (g *LogColumnArgs) GetFlags() uint32 {
	return g.Flags
}

func (g *LogColumnArgs) SetFlags(val uint32) {
	g.Flags = val
}

func (g *LogColumnArgs) GetCharset() string {
	return g.Charset
}

func (g *LogColumnArgs) SetCharset(val string) {
	g.Charset = val
}

func (g *LogColumnArgs) GetCollation() string {
	return g.Collation
}

func (g *LogColumnArgs) SetCollation(val string) {
	g.Collation = val
}

var logColumnDefaultDescriptor = hbuf.NewSyncDescriptor(func() hbuf.Descriptor {
	var logColumnDefault LogColumnDefault
	return hbuf.NewDataDescriptor(0, false, reflect.TypeOf(&logColumnDefault), map[uint16]hbuf.Descriptor{}, map[uint16]hbuf.Descriptor{
		1: hbuf.NewBoolDescriptor(unsafe.Offsetof(logColumnDefault.IsExpr), false),
		2: hbuf.NewStringDescriptor(unsafe.Offsetof(logColumnDefault.Sql), false),
	})
})

type LogColumnDefault struct {
	IsExpr bool   `json:"is_expr,omitempty" hbuf:"1"` //
	Sql    string `json:"sql,omitempty" hbuf:"2"`     //
}

func (g *LogColumnDefault) Descriptors() hbuf.Descriptor {
	return logColumnDefaultDescriptor.Desc()
}

func (g *LogColumnDefault) GetIsExpr() bool {
	return g.IsExpr
}

func (g *LogColumnDefault) SetIsExpr(val bool) {
	g.IsExpr = val
}

func (g *LogColumnDefault) GetSql() string {
	return g.Sql
}

func (g *LogColumnDefault) SetSql(val string) {
	g.Sql = val
}
