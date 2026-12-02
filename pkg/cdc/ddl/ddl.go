package ddl

import (
	"strconv"
	"strings"

	"github.com/pingcap/tidb/pkg/parser/format"
	"github.com/pingcap/tidb/pkg/parser/mysql"
	"github.com/pingcap/tidb/pkg/parser/types"
)

type InstanceId int64
type SchemaName string
type TableName string
type ColumnName string
type FieldType int

func (f FieldType) String() string {
	switch f {
	case TYPE_NUMBER:
		return "NUMBER"
	case TYPE_FLOAT:
		return "FLOAT"
	case TYPE_ENUM:
		return "ENUM"
	case TYPE_SET:
		return "SET"
	case TYPE_STRING:
		return "STRING"
	case TYPE_DATETIME:
		return "DATETIME"
	case TYPE_TIMESTAMP:
		return "TIMESTAMP"
	case TYPE_DATE:
		return "DATE"
	case TYPE_TIME:
		return "TIME"
	case TYPE_BIT:
		return "BIT"
	case TYPE_JSON:
		return "JSON"
	case TYPE_DECIMAL:
		return "DECIMAL"
	case TYPE_MEDIUM_INT:
		return "MEDIUMINT"
	case TYPE_BINARY:
		return "BINARY"
	case TYPE_POINT:
		return "POINT"
	default:
		return "UNKNOWN"
	}
}

const (
	TYPE_NUMBER    FieldType = iota + 1 // tinyint, smallint, int, bigint, year
	TYPE_FLOAT                          // float, double
	TYPE_ENUM                           // enum
	TYPE_SET                            // set
	TYPE_STRING                         // char, varchar, etc.
	TYPE_DATETIME                       // datetime
	TYPE_TIMESTAMP                      // timestamp
	TYPE_DATE                           // date
	TYPE_TIME                           // time
	TYPE_BIT                            // bit
	TYPE_JSON                           // json
	TYPE_DECIMAL                        // decimal
	TYPE_MEDIUM_INT
	TYPE_BINARY // binary, varbinary
	TYPE_POINT  // coordinates
)

type Database struct {
	Schemas []*Schema
	Index   map[SchemaName]*Schema
}

// String 生成所有库的建库和建表脚本。
func (d *Database) String() string {
	schemas := make([]string, 0, len(d.Schemas))
	for _, schema := range d.Schemas {
		schemas = append(schemas, schema.String())
	}
	return strings.Join(schemas, "\n\n")
}

// Schema 一个数据库的元数据：库名 + 表集合。
type Schema struct {
	Name   SchemaName
	Tables []*Table
	Index  map[TableName]*Table
}

// String 生成建库、切库和该库下的建表语句。
func (s *Schema) String() string {
	name := quoteIdentifier(string(s.Name))
	var sql strings.Builder
	sql.WriteString("CREATE DATABASE IF NOT EXISTS ")
	sql.WriteString(name)
	sql.WriteString(";\nUSE ")
	sql.WriteString(name)
	sql.WriteByte(';')
	for _, table := range s.Tables {
		sql.WriteString("\n\n")
		sql.WriteString(table.String())
		sql.WriteByte(';')
	}
	return sql.String()
}

type Index struct {
	Name        string
	Columns     []string
	Cardinality []uint64
	NoneUnique  uint64
	Visible     bool
	Definition  string // AST 还原的索引子句，保留前缀、表达式和索引选项。
	Inline      bool   // 索引已包含在列定义中。
}

// String 生成 CREATE TABLE 中的索引子句。
func (i *Index) String() string {
	if i.Definition != "" {
		return i.Definition
	}
	primary := i.isPrimary()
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
		sql.WriteString(quoteIdentifier(i.Name))
	}
	sql.WriteString(" (")
	for pos, name := range i.Columns {
		if pos > 0 {
			sql.WriteString(", ")
		}
		sql.WriteString(quoteIdentifier(name))
	}
	sql.WriteByte(')')
	if !primary && !i.Visible {
		sql.WriteString(" INVISIBLE")
	}
	return sql.String()
}

func (i *Index) isPrimary() bool {
	return strings.EqualFold(i.Name, "PRIMARY")
}

type Table struct {
	Name            TableName
	Columns         []*Column
	Indexes         []*Index
	Constraints     []string // 外键、检查等表级约束的 SQL。
	Options         []string // 引擎、默认字符集等表选项的 SQL。
	Partition       *PartitionInfo
	PKColumns       []int
	UnsignedColumns []int
}

// String 按列声明顺序生成 CREATE TABLE 语句。
func (t *Table) String() string {
	definitions := make([]string, 0, len(t.Columns)+len(t.Indexes)+len(t.Constraints))
	for _, column := range t.Columns {
		definitions = append(definitions, column.String())
	}

	hasPrimary := false
	for _, index := range t.Indexes {
		hasPrimary = hasPrimary || index.isPrimary()
		if !index.Inline {
			definitions = append(definitions, index.String())
		}
	}
	if !hasPrimary && len(t.PKColumns) > 0 {
		primary := Index{Name: "PRIMARY", Columns: make([]string, 0, len(t.PKColumns))}
		for _, offset := range t.PKColumns {
			primary.Columns = append(primary.Columns, string(t.Columns[offset].Name))
		}
		definitions = append(definitions, primary.String())
	}
	definitions = append(definitions, t.Constraints...)

	var sql strings.Builder
	sql.WriteString("CREATE TABLE IF NOT EXISTS ")
	sql.WriteString(quoteIdentifier(string(t.Name)))
	sql.WriteString(" (\n  ")
	sql.WriteString(strings.Join(definitions, ",\n  "))
	sql.WriteString("\n)")
	for _, option := range t.Options {
		sql.WriteByte(' ')
		sql.WriteString(option)
	}
	if t.Partition != nil {
		sql.WriteByte('\n')
		sql.WriteString(t.Partition.String())
	}
	return sql.String()
}

// PartitionInfo 一张表的分区结构，可还原为完整可执行的 PARTITION BY 子句。
type PartitionInfo struct {
	Method      string   // 分区方法：RANGE/LIST/HASH/KEY；COLUMNS 语法带后缀（如 "RANGE COLUMNS"）
	Expression  string   // 分区表达式 SQL 文本（如 unix_timestamp(`create_time`)）；COLUMNS 语法为列名列表（如 `a`, `b`）
	Num         uint64   // HASH/KEY 分区的 PARTITIONS N 数量；0 表示未指定
	Definitions []string // 各分区定义的 SQL 文本（含分区名与 VALUES 边界），按定义顺序
	Definition  string   // AST 还原的完整分区子句，保留分区算法和子分区。
}

// String 生成完整的 PARTITION BY 子句。
func (p *PartitionInfo) String() string {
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

type Column struct {
	Name              ColumnName       // 列名。
	Type              FieldType        // CDC 解码使用的类型分类。
	Collation         string           // 列的排序规则，可能继承自表。
	Args              Args             // 具体的 MySQL 类型及其声明参数。
	Comment           string           // 列注释的原文。
	IsAuto            bool             // 是否声明了 AUTO_INCREMENT。
	IsUnsigned        bool             // 是否为无符号类型，ZEROFILL 隐含 UNSIGNED。
	Nullable          *bool            // true 表示 NULL，false 表示 NOT NULL，nil 表示未声明。
	DefaultValue      *ColumnDefault   // 默认值，nil 表示未声明 DEFAULT。
	OnUpdateExpr      *string          // ON UPDATE 表达式，nil 表示未声明。
	ExplicitCollation *string          // 列定义中声明的 COLLATE 值，nil 表示未声明。
	Generated         *GeneratedColumn // 生成列定义，nil 表示未声明。
	ExtraClauses      []string         // 列级键、约束及其他尚无专用字段的子句。
	EnumValues        []string         // ENUM 的可选值，按声明顺序排列。
	SetValues         []string         // SET 的可选成员，按声明顺序排列。
	FixedSize         uint             // 定长 CHAR 的字符数或 BINARY 的字节数。
	MaxSize           uint             // CHAR、VARCHAR 的最大字符数或 BINARY、VARBINARY 的最大字节数。
}

// ColumnDefault 保存 DEFAULT 的 SQL 及其类型。
type ColumnDefault struct {
	SQL    string // DEFAULT 后的 SQL，包含所需的引号或括号。
	IsExpr bool   // 是否为函数调用等表达式。
}

// GeneratedColumn 保存生成列的表达式和存储方式。
type GeneratedColumn struct {
	Expr   string // 生成列的计算表达式 SQL。
	Stored bool   // true 表示 STORED，false 表示 VIRTUAL。
}

// String 根据列类型和属性生成列定义 SQL。
func (c *Column) String() string {
	const stringFlags = format.RestoreStringSingleQuotes | format.RestoreStringEscapeBackslash
	var sql strings.Builder
	sql.WriteString(quoteIdentifier(string(c.Name)))
	if tp := c.Args.fieldType(); tp != nil {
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
		sql.WriteString(defaultValue.SQL)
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

func quoteIdentifier(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

// Args 保存具体的 MySQL 列类型及其声明参数。
type Args struct {
	TypeCode  byte
	Length    *int // 长度或总精度，nil 表示省略。
	Scale     *int // 小数位数或小数秒精度，nil 表示省略。
	Flags     uint
	Charset   string
	Collation string
}

func (a Args) fieldType() *types.FieldType {
	if a.TypeCode == mysql.TypeUnspecified {
		return nil
	}
	tp := types.NewFieldType(a.TypeCode)
	tp.SetFlag(a.Flags)
	tp.SetCharset(a.Charset)
	tp.SetCollate(a.Collation)
	if a.Length != nil {
		tp.SetFlen(*a.Length)
	}
	if a.Scale != nil {
		tp.SetDecimal(*a.Scale)
	}
	return tp
}
