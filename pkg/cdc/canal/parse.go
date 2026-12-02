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
	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/ddl"
)

// ParseTable 从已解析的 AST 语句列表中提取 CREATE TABLE 的表结构
func ParseTable(name ddl.TableName, stmts []ast.StmtNode) *ddl.Table {
	for _, stmt := range stmts {
		t, ok := stmt.(*ast.CreateTableStmt)
		if !ok || t == nil {
			continue
		}
		return createTableToInfo(name, t)
	}
	return nil
}

func createTableToInfo(name ddl.TableName, t *ast.CreateTableStmt) *ddl.Table {
	table := &ddl.Table{
		Name:    name,
		Columns: make([]*ddl.Column, 0, len(t.Cols)),
	}
	if t.Table != nil && t.Table.Name.O != "" {
		table.Name = ddl.TableName(t.Table.Name.O)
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
		table.Columns = append(table.Columns, column)
		columnOffsets[col.Name.Name.L] = offset
		if column.IsUnsigned {
			table.UnsignedColumns = append(table.UnsignedColumns, offset)
		}

		for _, opt := range col.Options {
			name := string(column.Name)
			var noneUnique uint64
			switch opt.Tp {
			case ast.ColumnOptionPrimaryKey:
				name = "PRIMARY"
				table.PKColumns = append(table.PKColumns, offset)
			case ast.ColumnOptionUniqKey:
			case ast.ColumnOptionFulltext:
				noneUnique = 1
			default:
				continue
			}
			table.Indexes = append(table.Indexes, &ddl.Index{
				Name:       name,
				Columns:    []string{string(column.Name)},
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
				name = string(table.Columns[offset].Name)
				if constraint.Tp == ast.ConstraintPrimaryKey {
					table.PKColumns = append(table.PKColumns, offset)
				}
			}
			index.Columns = append(index.Columns, name)
			if index.Name == "" {
				index.Name = name
			}
		}

		table.Indexes = append(table.Indexes, index)
	}

	if t.Partition != nil {
		table.Partition = partitionToInfo(t.Partition)
	}
	return table
}

// partitionToInfo 提取分区方法、表达式和分区定义。
func partitionToInfo(p *ast.PartitionOptions) *ddl.PartitionInfo {
	ret := &ddl.PartitionInfo{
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
	c := &ddl.Column{Name: ddl.ColumnName(col.Name.Name.O)}
	if tp := col.Tp; tp != nil {
		c.Type = columnFieldType(tp)
		c.Collation = tp.GetCollate()
		flag := tp.GetFlag()
		c.IsUnsigned = pmysql.HasUnsignedFlag(flag) || pmysql.HasZerofillFlag(flag)

		c.Args = ddl.Args{
			TypeCode:  tp.GetType(),
			Flags:     flag,
			Charset:   tp.GetCharset(),
			Collation: tp.GetCollate(),
		}
		if length := tp.GetFlen(); length != types.UnspecifiedLength {
			c.Args.Length = &length
		}
		if scale := tp.GetDecimal(); scale != types.UnspecifiedLength {
			c.Args.Scale = &scale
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
			c.FixedSize = uint(length)
			c.MaxSize = c.FixedSize
		case pmysql.TypeVarchar, pmysql.TypeVarString:
			if length := tp.GetFlen(); length > 0 {
				c.MaxSize = uint(length)
			}
		}

		if c.Collation == "" && tp.GetCharset() == "" && !pmysql.HasBinaryFlag(flag) &&
			(c.Type == ddl.TYPE_STRING || c.Type == ddl.TYPE_ENUM || c.Type == ddl.TYPE_SET) {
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
				c.DefaultValue = &ddl.ColumnDefault{SQL: value, IsExpr: isDefaultExpression(opt.Expr)}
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
		return ddl.TYPE_NUMBER
	case pmysql.TypeInt24:
		return ddl.TYPE_MEDIUM_INT
	case pmysql.TypeFloat, pmysql.TypeDouble:
		return ddl.TYPE_FLOAT
	case pmysql.TypeNewDecimal:
		return ddl.TYPE_DECIMAL
	case pmysql.TypeEnum:
		return ddl.TYPE_ENUM
	case pmysql.TypeSet:
		return ddl.TYPE_SET
	case pmysql.TypeDatetime:
		return ddl.TYPE_DATETIME
	case pmysql.TypeTimestamp:
		return ddl.TYPE_TIMESTAMP
	case pmysql.TypeDate, pmysql.TypeNewDate:
		return ddl.TYPE_DATE
	case pmysql.TypeDuration:
		return ddl.TYPE_TIME
	case pmysql.TypeBit:
		return ddl.TYPE_BIT
	case pmysql.TypeJSON:
		return ddl.TYPE_JSON
	case pmysql.TypeGeometry:
		return ddl.TYPE_POINT
	case pmysql.TypeString, pmysql.TypeVarchar, pmysql.TypeVarString:
		if tp.GetCharset() == charset.CharsetBin {
			return ddl.TYPE_BINARY
		}
	}
	return ddl.TYPE_STRING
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
