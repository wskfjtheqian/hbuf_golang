package canal

import (
	"strconv"
	"strings"

	"github.com/pingcap/tidb/pkg/parser/ast"
	"github.com/pingcap/tidb/pkg/parser/format"
	"github.com/pingcap/tidb/pkg/parser/mysql"
	"github.com/pingcap/tidb/pkg/parser/types"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
)

// StringFieldType 返回 FieldType 枚举名，供日志与测试使用。
func StringFieldType(f ddl.FieldType) string {
	switch f {
	case ddl.FieldTypeNumber:
		return "NUMBER"
	case ddl.FieldTypeFloat:
		return "FLOAT"
	case ddl.FieldTypeEnum:
		return "ENUM"
	case ddl.FieldTypeSet:
		return "SET"
	case ddl.FieldTypeString:
		return "STRING"
	case ddl.FieldTypeDatetime:
		return "DATETIME"
	case ddl.FieldTypeTimestamp:
		return "TIMESTAMP"
	case ddl.FieldTypeDate:
		return "DATE"
	case ddl.FieldTypeTime:
		return "TIME"
	case ddl.FieldTypeBit:
		return "BIT"
	case ddl.FieldTypeJson:
		return "JSON"
	case ddl.FieldTypeDecimal:
		return "DECIMAL"
	case ddl.FieldTypeMediumInt:
		return "MEDIUMINT"
	case ddl.FieldTypeBinary:
		return "BINARY"
	case ddl.FieldTypePoint:
		return "POINT"
	default:
		return "UNKNOWN"
	}
}

// StringDatabase 生成所有库的建库和建表脚本。
func StringDatabase(d *ddl.Database) string {
	schemas := make([]string, 0, len(d.Schema))
	for _, schema := range d.Schema {
		schemas = append(schemas, StringSchema(schema))
	}
	return strings.Join(schemas, "\n\n")
}

// StringSchema 生成建库、切库和该库下的建表语句。
func StringSchema(s *ddl.Schema) string {
	name := QuoteIdentifier(s.Name)
	var sql strings.Builder
	sql.WriteString("CREATE DATABASE IF NOT EXISTS ")
	sql.WriteString(name)
	sql.WriteString(";\nUSE ")
	sql.WriteString(name)
	sql.WriteByte(';')
	for i := range s.Table {
		sql.WriteString("\n\n")
		sql.WriteString(StringTable(s.Table[i]))
		sql.WriteByte(';')
	}
	return sql.String()
}

// FindTable 按表名查找表（Table 为指针切片，直接返回对应指针）。
func FindTable(s *ddl.Schema, name string) *ddl.Table {
	for i := range s.Table {
		if s.Table[i].Name == name {
			return s.Table[i]
		}
	}
	return nil
}

// StringIndex 生成 CREATE TABLE 中的索引子句。
func StringIndex(i *ddl.Index) string {
	if i.Definition != "" {
		return i.Definition
	}
	primary := isPrimary(i)
	var sql strings.Builder
	switch {
	case primary:
		sql.WriteString("PRIMARY KEY")
	case i.NoneUnique == 0:
		sql.WriteString("UNIQUE KEY")
	default:
		sql.WriteString("KEY")
	}
	if !primary && i.Name != "" {
		sql.WriteByte(' ')
		sql.WriteString(QuoteIdentifier(i.Name))
	}
	sql.WriteString(" (")
	for pos, name := range i.Columns {
		if pos > 0 {
			sql.WriteString(", ")
		}
		sql.WriteString(QuoteIdentifier(name))
	}
	sql.WriteByte(')')
	if !primary && !i.Visible {
		sql.WriteString(" INVISIBLE")
	}
	return sql.String()
}

func isPrimary(i *ddl.Index) bool {
	return strings.EqualFold(i.Name, "PRIMARY")
}

// StringTable 按列声明顺序生成 CREATE TABLE 语句。
func StringTable(t *ddl.Table) string {
	definitions := make([]string, 0, len(t.Columns)+len(t.Indexes)+len(t.Constraints))
	for i := range t.Columns {
		definitions = append(definitions, StringColumn(&t.Columns[i]))
	}

	hasPrimary := false
	for i := range t.Indexes {
		hasPrimary = hasPrimary || isPrimary(&t.Indexes[i])
		if !t.Indexes[i].Inline {
			definitions = append(definitions, StringIndex(&t.Indexes[i]))
		}
	}
	if !hasPrimary && len(t.PkColumns) > 0 {
		primary := ddl.Index{Name: "PRIMARY", Columns: make([]string, 0, len(t.PkColumns))}
		for _, offset := range t.PkColumns {
			primary.Columns = append(primary.Columns, t.Columns[int(offset)].Name)
		}
		definitions = append(definitions, StringIndex(&primary))
	}
	definitions = append(definitions, t.Constraints...)

	var sql strings.Builder
	sql.WriteString("CREATE TABLE IF NOT EXISTS ")
	sql.WriteString(QuoteIdentifier(t.Name))
	sql.WriteString(" (\n  ")
	sql.WriteString(strings.Join(definitions, ",\n  "))
	sql.WriteString("\n)")
	for _, option := range t.Options {
		sql.WriteByte(' ')
		sql.WriteString(option)
	}
	if t.Partition != nil {
		sql.WriteByte('\n')
		sql.WriteString(StringPartition(t.Partition))
	}
	return sql.String()
}

// StringPartition 生成完整的 PARTITION BY 子句。
func StringPartition(p *ddl.Partition) string {
	if p.Definition != "" {
		return p.Definition
	}
	var sql strings.Builder
	sql.WriteString("PARTITION BY ")
	sql.WriteString(p.Method)
	if p.Expression != "" || strings.EqualFold(p.Method, "KEY") || strings.EqualFold(p.Method, "LINEAR KEY") {
		sql.WriteString(" (")
		sql.WriteString(p.Expression)
		sql.WriteByte(')')
	}
	if len(p.Definitions) > 0 {
		sql.WriteString("\n(")
		sql.WriteString(strings.Join(p.Definitions, ",\n "))
		sql.WriteByte(')')
	} else if p.Num > 0 {
		sql.WriteString(" PARTITIONS ")
		sql.WriteString(strconv.FormatUint(p.Num, 10))
	}
	return sql.String()
}

// StringColumn 根据列类型和属性生成列定义 SQL。
func StringColumn(c *ddl.Column) string {
	const stringFlags = format.RestoreStringSingleQuotes | format.RestoreStringEscapeBackslash
	var sql strings.Builder
	sql.WriteString(QuoteIdentifier(c.Name))
	if tp := FieldTypeOf(c.Args); tp != nil {
		switch c.Args.TypeCode {
		case mysql.TypeEnum:
			tp.SetElems(c.EnumValues)
		case mysql.TypeSet:
			tp.SetElems(c.SetValues)
		}
		sql.WriteByte(' ')
		_ = tp.Restore(format.NewRestoreCtx(stringFlags|format.RestoreKeyWordLowercase, &sql))
	}
	if c.ExplicitCollation != nil {
		sql.WriteString(" COLLATE ")
		sql.WriteString(*c.ExplicitCollation)
	}
	if generated := c.Generated; generated != nil {
		sql.WriteString(" GENERATED ALWAYS AS (")
		sql.WriteString(generated.Expr)
		sql.WriteByte(')')
		if generated.Stored {
			sql.WriteString(" STORED")
		} else {
			sql.WriteString(" VIRTUAL")
		}
	}
	if c.Nullable != nil {
		if *c.Nullable {
			sql.WriteString(" NULL")
		} else {
			sql.WriteString(" NOT NULL")
		}
	}
	if defaultValue := c.DefaultValue; defaultValue != nil {
		sql.WriteString(" DEFAULT ")
		sql.WriteString(defaultValue.Sql)
	}
	if c.OnUpdateExpr != nil {
		sql.WriteString(" ON UPDATE ")
		sql.WriteString(*c.OnUpdateExpr)
	}
	if c.IsAuto {
		sql.WriteString(" AUTO_INCREMENT")
	}
	for _, clause := range c.ExtraClauses {
		sql.WriteByte(' ')
		sql.WriteString(clause)
	}
	if c.Comment != "" {
		sql.WriteString(" COMMENT ")
		format.NewRestoreCtx(stringFlags, &sql).WriteString(c.Comment)
	}
	return sql.String()
}

// QuoteIdentifier 用反引号包裹标识符并转义内部反引号。
func QuoteIdentifier(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

// FieldTypeOf 按 Args 还原 parser 的 FieldType，供列定义 SQL 还原。
func FieldTypeOf(a ddl.Args) *types.FieldType {
	if a.TypeCode == mysql.TypeUnspecified {
		return nil
	}
	tp := types.NewFieldType(a.TypeCode)
	tp.SetFlag(uint(a.Flags))
	tp.SetCharset(a.Charset)
	tp.SetCollate(a.Collation)
	if a.Length != nil {
		tp.SetFlen(int(*a.Length))
	}
	if a.Scale != nil {
		tp.SetDecimal(int(*a.Scale))
	}
	return tp
}

// alterTableLogRows 将一个 ALTER TABLE 子句转换为日志行；无对应枚举的子句返回 nil。
func alterTableLogRows(schema string, table string, spec *ast.AlterTableSpec) []*ddl.Row {
	newRow := func() *ddl.Row {
		return &ddl.Row{
			Action:     ddl.ActionAlterTable,
			SchemaName: schema,
			AlterTable: &ddl.AlterTable{TableName: table},
		}
	}

	switch spec.Tp {
	case ast.AlterTableAddColumns:
		rows := make([]*ddl.Row, 0, len(spec.NewColumns))
		for _, col := range spec.NewColumns {
			row := newRow()
			row.AlterTable.Action = ddl.AlterActionAddColumn
			row.AlterTable.Column = *columnToColumn(col, "")
			rows = append(rows, row)
		}
		return rows
	case ast.AlterTableDropColumn:
		row := newRow()
		row.AlterTable.Action = ddl.AlterActionDropColumn
		if len(spec.NewColumns) > 0 {
			row.AlterTable.Column = *columnToColumn(spec.NewColumns[0], "")
		} else if spec.OldColumnName != nil {
			row.AlterTable.Column = ddl.Column{Name: spec.OldColumnName.Name.O}
		}
		return []*ddl.Row{row}
	case ast.AlterTableModifyColumn, ast.AlterTableChangeColumn:
		row := newRow()
		row.AlterTable.Action = ddl.AlterActionModifyColumn
		if len(spec.NewColumns) > 0 {
			row.AlterTable.Column = *columnToColumn(spec.NewColumns[0], "")
		}
		if spec.OldColumnName != nil {
			name := spec.OldColumnName.Name.O
			row.AlterTable.OldName = &name
		}
		return []*ddl.Row{row}
	case ast.AlterTableRenameColumn:
		row := newRow()
		row.AlterTable.Action = ddl.AlterActionRenameColumn
		if spec.OldColumnName != nil {
			name := spec.OldColumnName.Name.O
			row.AlterTable.OldName = &name
		}
		if spec.NewColumnName != nil {
			name := spec.NewColumnName.Name.O
			row.AlterTable.NewName = &name
		}
		if len(spec.NewColumns) > 0 {
			row.AlterTable.Column = *columnToColumn(spec.NewColumns[0], "")
		}
		return []*ddl.Row{row}
	case ast.AlterTableAlterColumn:
		row := newRow()
		row.AlterTable.Action = ddl.AlterActionAlterColumn
		if len(spec.NewColumns) > 0 {
			row.AlterTable.Column = *columnToColumn(spec.NewColumns[0], "")
			// parser 对 SET DEFAULT 生成 ColumnOptionNoOption + Expr；无该 Option 即 DROP DEFAULT。
			for _, opt := range spec.NewColumns[0].Options {
				if opt.Tp != ast.ColumnOptionNoOption || opt.Expr == nil {
					continue
				}
				if sql := restoreSQL(opt.Expr); sql != "" {
					row.AlterTable.Column.DefaultValue = &ddl.ColumnDefault{IsExpr: isDefaultExpression(opt.Expr), Sql: sql}
				}
				break
			}
		}
		return []*ddl.Row{row}
	case ast.AlterTableDropIndex:
		row := newRow()
		row.AlterTable.Action = ddl.AlterActionDropIndex
		name := spec.Name
		if name == "" {
			name = spec.IndexName.O
		}
		row.AlterTable.OldName = &name
		return []*ddl.Row{row}
	case ast.AlterTableDropPrimaryKey:
		row := newRow()
		row.AlterTable.Action = ddl.AlterActionDropPrimaryKey
		return []*ddl.Row{row}
	case ast.AlterTableRenameIndex:
		row := newRow()
		row.AlterTable.Action = ddl.AlterActionRenameIndex
		oldName := spec.FromKey.O
		newName := spec.ToKey.O
		row.AlterTable.OldName = &oldName
		row.AlterTable.NewName = &newName
		return []*ddl.Row{row}
	case ast.AlterTableIndexInvisible:
		row := newRow()
		row.AlterTable.Action = ddl.AlterActionIndexInvisible
		name := spec.IndexName.O
		visible := spec.Visibility != ast.IndexVisibilityInvisible
		row.AlterTable.OldName = &name
		row.AlterTable.Visible = &visible
		return []*ddl.Row{row}
	case ast.AlterTableAddPartitions, ast.AlterTableDropPartition, ast.AlterTableTruncatePartition,
		ast.AlterTableCoalescePartitions, ast.AlterTableReorganizePartition, ast.AlterTableRemovePartitioning:
		row := newRow()
		switch spec.Tp {
		case ast.AlterTableAddPartitions:
			row.AlterTable.Action = ddl.AlterActionAddPartitions
		case ast.AlterTableDropPartition:
			row.AlterTable.Action = ddl.AlterActionDropPartition
		case ast.AlterTableTruncatePartition:
			row.AlterTable.Action = ddl.AlterActionTruncatePartition
		case ast.AlterTableCoalescePartitions:
			row.AlterTable.Action = ddl.AlterActionCoalescePartitions
		case ast.AlterTableReorganizePartition:
			row.AlterTable.Action = ddl.AlterActionReorganizePartition
		case ast.AlterTableRemovePartitioning:
			row.AlterTable.Action = ddl.AlterActionRemovePartitioning
		}
		definition := restoreSQL(spec)
		row.AlterTable.Definition = &definition
		return []*ddl.Row{row}
	default:
		return nil
	}
}
