package canal

import (
	"sort"
	"strconv"
	"strings"

	"github.com/pingcap/tidb/pkg/parser/ast"
	"github.com/pingcap/tidb/pkg/parser/format"
	pmysql "github.com/pingcap/tidb/pkg/parser/mysql"
	"github.com/pingcap/tidb/pkg/parser/types"
)

type SchemaName string
type TableName string
type ColumnName string
type FieldType int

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

func (d *Database) String() string {
	var s strings.Builder
	for _, schema := range d.Schemas {
		s.WriteString(schema.String())
		s.WriteString("\n")
	}
	return s.String()
}

// Schema 一个数据库的元数据：库名 + 表集合。
type Schema struct {
	Name   SchemaName
	Tables []*Table
	Index  map[TableName]*Table
}

// String 还原建库语句与库下全部表的建表语句，可直接作为 SQL 脚本执行
// （供 schema 快照持久化与目标端重建使用）。
func (c *Schema) String() string {
	var s strings.Builder
	s.WriteString("CREATE DATABASE IF NOT EXISTS `")
	s.WriteString(string(c.Name))
	s.WriteString("`;\nUSE `")
	s.WriteString(string(c.Name))
	s.WriteString("`;\n")
	for _, table := range c.Tables {
		s.WriteString("\n")
		s.WriteString(table.String())
		s.WriteString(";\n")
	}
	return s.String()
}

type Table struct {
	Name            TableName
	Columns         []*Column
	Index           map[ColumnName]*Column
	Partition       *PartitionInfo
	UnsignedColumns []int
}

// PartitionInfo 一张表的分区结构，可还原为完整可执行的 PARTITION BY 子句。
type PartitionInfo struct {
	Method      string   // 分区方法：RANGE/LIST/HASH/KEY；COLUMNS 语法带后缀（如 "RANGE COLUMNS"）
	Expression  string   // 分区表达式 SQL 文本（如 unix_timestamp(`create_time`)）；COLUMNS 语法为列名列表（如 `a`, `b`）
	Num         uint64   // HASH/KEY 分区的 PARTITIONS N 数量；0 表示未指定
	Definitions []string // 各分区定义的 SQL 文本（含分区名与 VALUES 边界），按定义顺序
}

// String 还原 CREATE TABLE 语句：列定义（Columns 已按主键列提前）+ 表级
// PRIMARY KEY（由 KeyIndex 反推）+ 完整分区子句（Partition 非 nil 时）。
func (c *Table) String() string {
	// 主键列：KeyIndex > 0，Columns 已按主键定义顺序排最前。
	var pk []ColumnName
	for _, col := range c.Columns {
		if col.KeyIndex > 0 {
			pk = append(pk, col.Name)
		}
	}
	var s strings.Builder
	s.WriteString("CREATE TABLE IF NOT EXISTS `")
	s.WriteString(string(c.Name))
	s.WriteString("` (\n")
	for i, col := range c.Columns {
		s.WriteString("  ")
		s.WriteString(col.String())
		// 主键行之前的列需尾逗号；无主键时最后一列不加。
		if i < len(c.Columns)-1 || len(pk) > 0 {
			s.WriteString(",")
		}
		s.WriteString("\n")
	}
	if len(pk) > 0 {
		s.WriteString("  PRIMARY KEY (")
		for i, name := range pk {
			if i > 0 {
				s.WriteString(", ")
			}
			s.WriteByte('`')
			s.WriteString(string(name))
			s.WriteByte('`')
		}
		s.WriteString(")\n")
	}
	s.WriteString(")")
	if c.Partition != nil {
		s.WriteString("\n")
		s.WriteString(c.Partition.String())
	}
	return s.String()
}

// String 还原完整可执行的 PARTITION BY 子句：
//
//	PARTITION BY RANGE (unix_timestamp(`create_time`))
//	(PARTITION `p20251001` VALUES LESS THAN (1759276800),
//	 PARTITION `p20251201` VALUES LESS THAN (1764547200))
func (p *PartitionInfo) String() string {
	var s strings.Builder
	s.WriteString("PARTITION BY ")
	s.WriteString(p.Method)
	if p.Expression != "" {
		s.WriteString(" (")
		s.WriteString(p.Expression)
		s.WriteString(")")
	}
	// PARTITIONS N 仅对 HASH/KEY（无显式分区定义）合法；RANGE/LIST 的显式定义
	// 已隐含分区数（parser 归一化 Num = len(Definitions)），输出会导致语法报错。
	if p.Num > 0 && len(p.Definitions) == 0 {
		s.WriteString(" PARTITIONS ")
		s.WriteString(strconv.FormatUint(p.Num, 10))
	}
	if len(p.Definitions) > 0 {
		s.WriteString("\n(")
		for i, def := range p.Definitions {
			if i > 0 {
				s.WriteString(",\n ")
			}
			s.WriteString(def)
		}
		s.WriteString(")")
	}
	return s.String()
}

type Column struct {
	Name     ColumnName
	Type     string
	Args     string
	Comment  string
	KeyIndex int
	IsNull   bool
	Default  *string
	Charset  string
	Unsigned bool
}

// String 还原列定义 SQL 片段，如：
//
//	`id` bigint(20) NOT NULL COMMENT '游戏ID'
//
// Type/Args 为 INFORMATION_SCHEMA 语义（如 "varchar" + "(255)"），Charset 仅
// 显式声明时输出；Default 为 restore 后的 SQL 文本（含引号），直接拼接。
func (c *Column) String() string {
	var s strings.Builder
	s.WriteByte('`')
	s.WriteString(string(c.Name))
	s.WriteString("` ")
	s.WriteString(c.Type)
	s.WriteString(c.Args)
	if c.Unsigned {
		s.WriteString(" UNSIGNED")
	}
	if c.Charset != "" {
		s.WriteString(" CHARACTER SET ")
		s.WriteString(c.Charset)
	}
	if c.IsNull {
		s.WriteString(" NULL")
	} else {
		s.WriteString(" NOT NULL")
	}
	if c.Default != nil {
		s.WriteString(" DEFAULT ")
		s.WriteString(*c.Default)
	}
	if c.Comment != "" {
		s.WriteString(" COMMENT '")
		s.WriteString(strings.ReplaceAll(c.Comment, "'", "\\'"))
		s.WriteByte('\'')
	}
	return s.String()
}

// ParseTable 从已解析的 AST 语句列表中提取 CREATE TABLE 的表结构
func ParseTable(name TableName, stmts []ast.StmtNode) *Table {
	for _, stmt := range stmts {
		t, ok := stmt.(*ast.CreateTableStmt)
		if !ok {
			continue
		}
		return createTableToInfo(name, t)
	}
	return nil
}

// createTableToInfo 把 CREATE TABLE 的 AST 直接转换为 Table，无需回源查询：
func createTableToInfo(name TableName, t *ast.CreateTableStmt) *Table {
	info := &Table{
		Name:            name,
		Columns:         make([]*Column, 0, len(t.Cols)),
		Index:           make(map[ColumnName]*Column, len(t.Cols)),
		UnsignedColumns: make([]int, 0),
	}
	// CREATE 语句自带权威表名（可能库限定），优先采用；解析到空名时用调用方给定的 name。
	if tbl := t.Table.Name.String(); tbl != "" {
		info.Name = TableName(tbl)
	}
	// 主键列（定义顺序）：表级 PRIMARY KEY 约束 + 列级 PRIMARY KEY 选项。
	var pk []ColumnName
	for _, con := range t.Constraints {
		if con.Tp != ast.ConstraintPrimaryKey {
			continue
		}
		for _, key := range con.Keys {
			if key.Column != nil {
				pk = append(pk, ColumnName(key.Column.Name.String()))
			}
		}
	}
	for _, col := range t.Cols {
		for _, opt := range col.Options {
			if opt.Tp == ast.ColumnOptionPrimaryKey {
				pk = append(pk, ColumnName(col.Name.Name.String()))
			}
		}
	}
	// KeyIndex：主键第一列赋最大值 len(pk)，稳定排序后主键列按定义顺序排最前；
	// KeyIndex > 0 即为主键列。
	pkIndex := make(map[ColumnName]int, len(pk))
	for i, n := range pk {
		pkIndex[n] = len(pk) - i
	}
	for _, col := range t.Cols {
		c := columnToColumn(col)
		if c.Unsigned {
			info.UnsignedColumns = append(info.UnsignedColumns, len(info.Columns))
		}

		c.KeyIndex = pkIndex[c.Name]
		info.Columns = append(info.Columns, c)

	}
	// 稳定排序：主键列提前（保持主键定义顺序），其余列保持定义顺序。
	sort.SliceStable(info.Columns, func(i, j int) bool {
		return info.Columns[i].KeyIndex > info.Columns[j].KeyIndex
	})
	for _, col := range info.Columns {
		info.Index[col.Name] = col
	}
	// 分区结构（方法/表达式/各分区定义），未分区表为 nil。
	if t.Partition != nil {
		info.Partition = partitionToInfo(t.Partition)
	}
	return info
}

// partitionToInfo 从 AST 提取分区结构：方法名、表达式/列名与各分区定义。
// 定义经 Restore 还原为原始 SQL 文本（依赖 expr.go 注入的字面量工厂），
// 与 String() 配合可无损还原 PARTITION BY 子句。
func partitionToInfo(p *ast.PartitionOptions) *PartitionInfo {
	ret := &PartitionInfo{
		Method: p.Tp.String(),
		Num:    p.Num,
	}
	// COLUMNS 语法：RANGE COLUMNS / LIST COLUMNS，方法名带后缀，表达式为列名列表。
	if (p.Tp == ast.PartitionTypeRange || p.Tp == ast.PartitionTypeList) && p.ColumnNames != nil {
		ret.Method += " COLUMNS"
	}
	switch {
	case p.ColumnNames != nil:
		names := make([]string, 0, len(p.ColumnNames))
		for _, col := range p.ColumnNames {
			names = append(names, "`"+col.Name.String()+"`")
		}
		ret.Expression = strings.Join(names, ", ")
	case p.Expr != nil:
		ret.Expression = restoreExpr(p.Expr)
	}
	for _, def := range p.Definitions {
		ret.Definitions = append(ret.Definitions, restorePartitionDefinition(def))
	}
	return ret
}

// columnToColumn 把 AST 列定义转换为 Column。Type/Args 与 INFORMATION_SCHEMA
func columnToColumn(col *ast.ColumnDef) *Column {
	c := &Column{
		Name:   ColumnName(col.Name.Name.String()),
		IsNull: true,
	}
	if col.Tp != nil {
		c.Type, c.Args = splitFieldType(col.Tp)
		c.Unsigned = pmysql.HasUnsignedFlag(col.Tp.GetFlag())
		if cs := col.Tp.GetCharset(); cs != "" && cs != "binary" {
			c.Charset = cs
		}
	}
	for _, opt := range col.Options {
		switch opt.Tp {
		case ast.ColumnOptionNotNull:
			c.IsNull = false
		case ast.ColumnOptionDefaultValue:
			if d := restoreExpr(opt.Expr); d != "" {
				c.Default = &d
			}
		case ast.ColumnOptionComment:
			c.Comment = restoreComment(opt.Expr)
		}
	}
	return c
}

// splitFieldType 把 AST 字段类型拆成 Type（小写类型名）与 Args（参数部分），
func splitFieldType(tp *types.FieldType) (string, string) {
	s := strings.ToLower(tp.CompactStr())
	typ := types.TypeToStr(tp.GetType(), tp.GetCharset())
	return typ, strings.TrimPrefix(s, typ)
}

// restoreExpr 把 AST 节点还原为 SQL 文本（用于 DEFAULT 值、分区表达式与分区定义）。
func restoreExpr(node ast.Node) string {
	if node == nil {
		return ""
	}
	var sb strings.Builder
	rc := format.NewRestoreCtx(format.DefaultRestoreFlags, &sb)
	if err := node.Restore(rc); err != nil {
		return ""
	}
	return sb.String()
}

// restorePartitionDefinition 还原分区定义为 SQL 文本（PartitionDefinition 未实现
// ast.Node 接口，需单独处理）。
func restorePartitionDefinition(def *ast.PartitionDefinition) string {
	var sb strings.Builder
	rc := format.NewRestoreCtx(format.DefaultRestoreFlags, &sb)
	if err := def.Restore(rc); err != nil {
		return ""
	}
	return sb.String()
}

// restoreComment 与 INFORMATION_SCHEMA.COLUMN_COMMENT 语义对齐：返回去引号的
func restoreComment(expr ast.ExprNode) string {
	if v, ok := expr.(ast.ValueExpr); ok {
		return v.GetString()
	}
	return restoreExpr(expr)
}

type node struct {
	db    string
	table string
}

func parseStmt(stmt ast.StmtNode) (ns []*node) {
	switch t := stmt.(type) {
	case *ast.RenameTableStmt:
		ns = make([]*node, len(t.TableToTables))
		for i, tableInfo := range t.TableToTables {
			ns[i] = &node{
				db:    tableInfo.OldTable.Schema.String(),
				table: tableInfo.OldTable.Name.String(),
			}
		}
	case *ast.AlterTableStmt:
		n := &node{
			db:    t.Table.Schema.String(),
			table: t.Table.Name.String(),
		}
		ns = []*node{n}
	case *ast.DropTableStmt:
		ns = make([]*node, len(t.Tables))
		for i, table := range t.Tables {
			ns[i] = &node{
				db:    table.Schema.String(),
				table: table.Name.String(),
			}
		}
	case *ast.CreateTableStmt:
		n := &node{
			db:    t.Table.Schema.String(),
			table: t.Table.Name.String(),
		}
		ns = []*node{n}
	case *ast.TruncateTableStmt:
		n := &node{
			db:    t.Table.Schema.String(),
			table: t.Table.Name.String(),
		}
		ns = []*node{n}
	case *ast.CreateIndexStmt:
		n := &node{
			db:    t.Table.Schema.String(),
			table: t.Table.Name.String(),
		}
		ns = []*node{n}
	case *ast.DropIndexStmt:
		n := &node{
			db:    t.Table.Schema.String(),
			table: t.Table.Name.String(),
		}
		ns = []*node{n}
	}
	return ns
}
