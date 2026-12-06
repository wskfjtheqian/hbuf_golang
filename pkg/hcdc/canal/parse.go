package canal

import (
	"slices"
	"strings"

	"github.com/pingcap/tidb/pkg/parser/ast"
	"github.com/pingcap/tidb/pkg/parser/charset"
	"github.com/pingcap/tidb/pkg/parser/format"
	pmysql "github.com/pingcap/tidb/pkg/parser/mysql"
	"github.com/pingcap/tidb/pkg/parser/opcode"
	"github.com/pingcap/tidb/pkg/parser/types"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
)

// ParseTable 从已解析的 AST 语句列表中提取 CREATE TABLE 的表结构
// 本文件负责 DDL AST 的两类转换：AST → ddl 结构（运行期 schema，供 binlog
// 行解码使用）与 AST → log 结构（hbuf 序列化日志，供消费端持久化重建），
// 两者的列/索引/约束/分区提取规则须保持一致。
func ParseTable(name string, stmts []ast.StmtNode) *ddl.Table {
	for _, stmt := range stmts {
		t, ok := stmt.(*ast.CreateTableStmt)
		if !ok || t == nil {
			continue
		}
		table := createTableToInfo(name, t)
		// 原始 CREATE TABLE 语句（dump 建表行/快照恢复共用），与 ParseCreateTable 一致。
		table.CreateSql = restoreSQL(t)
		return table
	}
	return nil
}

func createTableToInfo(name string, t *ast.CreateTableStmt) *ddl.Table {
	table := &ddl.Table{
		Name:    name,
		Columns: make([]ddl.Column, 0, len(t.Cols)),
	}
	if t.Table != nil && t.Table.Name.O != "" {
		table.Name = t.Table.Name.O
	}

	var tableCollation string
	for _, opt := range t.Options {
		if sql := restoreSQL(opt); sql != "" {
			table.Options = append(table.Options, sql)
		}
		if opt.Tp == ast.TableOptionCollate {
			tableCollation = opt.StrValue
		}
	}

	// binlog 行按建表时的列顺序存放，下标直接对应 Columns。
	columnOffsets := make(map[string]int, len(t.Cols))
	for offset, col := range t.Cols {
		column := columnToColumn(col, tableCollation)
		table.Columns = append(table.Columns, *column)
		columnOffsets[col.Name.Name.L] = offset
		if column.IsUnsigned {
			table.UnsignedColumns = append(table.UnsignedColumns, int32(offset))
		}

		for _, opt := range col.Options {
			name := column.Name
			var noneUnique uint64
			switch opt.Tp {
			case ast.ColumnOptionPrimaryKey:
				name = "PRIMARY"
				table.PkColumns = append(table.PkColumns, int32(offset))
			case ast.ColumnOptionUniqKey:
			case ast.ColumnOptionFulltext:
				noneUnique = 1
			default:
				continue
			}
			table.Indexes = append(table.Indexes, ddl.Index{
				Name:       name,
				Columns:    []string{column.Name},
				NoneUnique: noneUnique,
				Visible:    true,
				Inline:     true,
			})
		}
	}

	for _, constraint := range t.Constraints {
		name := constraint.Name
		var noneUnique uint64
		switch constraint.Tp {
		case ast.ConstraintPrimaryKey:
			name = "PRIMARY"
		case ast.ConstraintUniq, ast.ConstraintUniqKey, ast.ConstraintUniqIndex:
		case ast.ConstraintKey, ast.ConstraintIndex, ast.ConstraintFulltext, ast.ConstraintVector, ast.ConstraintColumnar:
			noneUnique = 1
		case ast.ConstraintForeignKey, ast.ConstraintCheck:
			if sql := restoreSQL(constraint); sql != "" {
				table.Constraints = append(table.Constraints, sql)
			}
			continue
		default:
			continue
		}
		index := &ddl.Index{
			Name:       name,
			Columns:    make([]string, 0, len(constraint.Keys)),
			NoneUnique: noneUnique,
			Visible:    constraint.Option == nil || constraint.Option.Visibility != ast.IndexVisibilityInvisible,
			Definition: restoreSQL(constraint),
		}

		for _, part := range constraint.Keys {
			if part.Column == nil {
				index.Columns = append(index.Columns, restoreSQL(part.Expr))
				continue
			}

			name := part.Column.Name.O
			if offset, ok := columnOffsets[part.Column.Name.L]; ok {
				name = table.Columns[offset].Name
				if constraint.Tp == ast.ConstraintPrimaryKey {
					table.PkColumns = append(table.PkColumns, int32(offset))
				}
			}
			index.Columns = append(index.Columns, name)
			if index.Name == "" {
				index.Name = name
			}
		}

		table.Indexes = append(table.Indexes, *index)
	}

	if t.Partition != nil {
		table.Partition = partitionToInfo(t.Partition)
	}
	return table
}

// ParseCreateTable 从 CREATE TABLE 的 AST 语句列表中提取日志表结构，供全量同步建目标表
// 等场景复用；无 CREATE TABLE 语句时返回 nil。协议合并后日志结构与运行期结构统一为
// ddl.Table，直接复用 createTableToInfo 并附加原始 CREATE TABLE 语句。
func ParseCreateTable(stmts []ast.StmtNode) *ddl.Table {
	for _, stmt := range stmts {
		if t, ok := stmt.(*ast.CreateTableStmt); ok && t != nil {
			table := createTableToInfo(t.Table.Name.O, t)
			// 原始 CREATE TABLE 语句，消费端据此保存表结构快照（增量 DDL 与全量 dump 共用）。
			table.CreateSql = restoreSQL(t)
			return table
		}
	}
	return nil
}

// partitionToInfo 提取分区方法、表达式和分区定义。
func partitionToInfo(p *ast.PartitionOptions) *ddl.Partition {
	ret := &ddl.Partition{
		Method:     p.Tp.String(),
		Num:        p.Num,
		Definition: restoreSQL(p),
	}
	// COLUMNS 语法：RANGE COLUMNS / LIST COLUMNS，方法名带后缀，表达式为列名列表。
	if (p.Tp == ast.PartitionTypeRange || p.Tp == ast.PartitionTypeList) && p.ColumnNames != nil {
		ret.Method += " COLUMNS"
	}
	switch {
	case p.ColumnNames != nil:
		names := make([]string, 0, len(p.ColumnNames))
		for _, col := range p.ColumnNames {
			names = append(names, "`"+strings.ReplaceAll(col.Name.O, "`", "``")+"`")
		}
		ret.Expression = strings.Join(names, ", ")
	case p.Expr != nil:
		ret.Expression = restoreSQL(p.Expr)
	}
	for _, def := range p.Definitions {
		ret.Definitions = append(ret.Definitions, restorePartitionDefinition(def))
	}
	return ret
}

func columnToColumn(col *ast.ColumnDef, tableCollation string) *ddl.Column {
	c := &ddl.Column{Name: col.Name.Name.O}
	if tp := col.Tp; tp != nil {
		c.Type = columnFieldType(tp)
		c.Collation = tp.GetCollate()
		flag := tp.GetFlag()
		c.IsUnsigned = pmysql.HasUnsignedFlag(flag) || pmysql.HasZerofillFlag(flag)

		c.Args = ddl.Args{
			TypeCode:  uint8(tp.GetType()),
			Flags:     uint32(flag),
			Charset:   tp.GetCharset(),
			Collation: tp.GetCollate(),
		}
		if length := tp.GetFlen(); length != types.UnspecifiedLength {
			l := int32(length)
			c.Args.Length = &l
		}
		if scale := tp.GetDecimal(); scale != types.UnspecifiedLength {
			s := int32(scale)
			c.Args.Scale = &s
		}

		switch tp.GetType() {
		case pmysql.TypeEnum:
			c.EnumValues = slices.Clone(tp.GetElems())
		case pmysql.TypeSet:
			c.SetValues = slices.Clone(tp.GetElems())
		case pmysql.TypeString:
			length := tp.GetFlen()
			if length == types.UnspecifiedLength {
				length = 1
			}
			c.FixedSize = uint32(length)
			c.MaxSize = c.FixedSize
		case pmysql.TypeVarchar, pmysql.TypeVarString:
			if length := tp.GetFlen(); length > 0 {
				c.MaxSize = uint32(length)
			}
		}

		if c.Collation == "" && tp.GetCharset() == "" && !pmysql.HasBinaryFlag(flag) &&
			(c.Type == ddl.FieldTypeString || c.Type == ddl.FieldTypeEnum || c.Type == ddl.FieldTypeSet) {
			c.Collation = tableCollation
		}
	}

	for _, opt := range col.Options {
		switch opt.Tp {
		case ast.ColumnOptionNull, ast.ColumnOptionNotNull:
			nullable := opt.Tp == ast.ColumnOptionNull
			c.Nullable = &nullable
		case ast.ColumnOptionComment:
			if value, ok := opt.Expr.(ast.ValueExpr); ok {
				c.Comment = value.GetString()
			}
		case ast.ColumnOptionAutoIncrement:
			c.IsAuto = true
		case ast.ColumnOptionGenerated:
			if expr := restoreSQL(opt.Expr); expr != "" {
				c.Generated = &ddl.GeneratedColumn{Expr: expr, Stored: opt.Stored}
			}
		case ast.ColumnOptionDefaultValue:
			if value, ok := strings.CutPrefix(restoreSQL(opt), "DEFAULT "); ok {
				c.DefaultValue = &ddl.ColumnDefault{Sql: value, IsExpr: isDefaultExpression(opt.Expr)}
			}
		case ast.ColumnOptionOnUpdate:
			if expr := restoreSQL(opt.Expr); expr != "" {
				c.OnUpdateExpr = &expr
			}
		case ast.ColumnOptionCollate:
			collation := opt.StrValue
			c.Collation = collation
			c.ExplicitCollation = &collation
		default:
			if sql := restoreSQL(opt); sql != "" {
				c.ExtraClauses = append(c.ExtraClauses, sql)
			}
		}
	}
	return c
}

func columnFieldType(tp *types.FieldType) ddl.FieldType {
	switch tp.GetType() {
	case pmysql.TypeTiny, pmysql.TypeShort, pmysql.TypeLong, pmysql.TypeLonglong, pmysql.TypeYear:
		return ddl.FieldTypeNumber
	case pmysql.TypeInt24:
		return ddl.FieldTypeMediumInt
	case pmysql.TypeFloat, pmysql.TypeDouble:
		return ddl.FieldTypeFloat
	case pmysql.TypeNewDecimal:
		return ddl.FieldTypeDecimal
	case pmysql.TypeEnum:
		return ddl.FieldTypeEnum
	case pmysql.TypeSet:
		return ddl.FieldTypeSet
	case pmysql.TypeDatetime:
		return ddl.FieldTypeDatetime
	case pmysql.TypeTimestamp:
		return ddl.FieldTypeTimestamp
	case pmysql.TypeDate, pmysql.TypeNewDate:
		return ddl.FieldTypeDate
	case pmysql.TypeDuration:
		return ddl.FieldTypeTime
	case pmysql.TypeBit:
		return ddl.FieldTypeBit
	case pmysql.TypeJSON:
		return ddl.FieldTypeJson
	case pmysql.TypeGeometry:
		return ddl.FieldTypePoint
	case pmysql.TypeString, pmysql.TypeVarchar, pmysql.TypeVarString:
		if tp.GetCharset() == charset.CharsetBin {
			return ddl.FieldTypeBinary
		}
	}
	return ddl.FieldTypeString
}

func isDefaultExpression(expr ast.ExprNode) bool {
	if signed, ok := expr.(*ast.UnaryOperationExpr); ok && (signed.Op == opcode.Plus || signed.Op == opcode.Minus) {
		expr = signed.V
	}
	_, isLiteral := expr.(ast.ValueExpr)
	return expr != nil && !isLiteral
}

func restoreSQL(node ast.Node) string {
	if node == nil {
		return ""
	}
	var sb strings.Builder
	rc := format.NewRestoreCtx(format.DefaultRestoreFlags|format.RestoreStringEscapeBackslash, &sb)
	if err := node.Restore(rc); err != nil {
		return ""
	}
	return sb.String()
}

// restorePartitionDefinition 还原分区定义为 SQL 文本（PartitionDefinition 未实现
// ast.Node 接口，需单独处理）。
func restorePartitionDefinition(def *ast.PartitionDefinition) string {
	var sb strings.Builder
	rc := format.NewRestoreCtx(format.DefaultRestoreFlags|format.RestoreStringEscapeBackslash, &sb)
	if err := def.Restore(rc); err != nil {
		return ""
	}
	return sb.String()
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
