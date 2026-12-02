package ddl_test

import (
	"testing"

	"github.com/pingcap/tidb/pkg/parser"
	"github.com/pingcap/tidb/pkg/parser/ast"
	"github.com/stretchr/testify/require"
	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/canal"
	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/ddl"
)

func parseTable(t *testing.T, sql string) *ddl.Table {
	t.Helper()
	stmts, _, err := parser.New().Parse(sql, "", "")
	require.NoError(t, err, "%s", sql)
	table := canal.ParseTable("", stmts)
	require.NotNil(t, table)
	return table
}

func TestColumnStringRendersDeclaredSQLType(t *testing.T) {
	table := parseTable(t, `
		CREATE TABLE readings (
			small_value TINYINT(2) UNSIGNED,
			medium_value MEDIUMINT,
			big_value BIGINT,
			price DECIMAL(16, 5) UNSIGNED,
			label VARCHAR(12) CHARACTER SET latin1 COLLATE latin1_bin NOT NULL,
			payload VARBINARY(17),
			mode ENUM('A,B', 'O''Day', 'back\\slash'),
			updated_at TIMESTAMP(6) DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6)
		)
	`)
	restored := parseTable(t, table.String())
	want := []struct {
		kind ddl.FieldType
		sql  string
	}{
		{ddl.TYPE_NUMBER, "`small_value` tinyint(2) unsigned"},
		{ddl.TYPE_MEDIUM_INT, "`medium_value` mediumint"},
		{ddl.TYPE_NUMBER, "`big_value` bigint"},
		{ddl.TYPE_DECIMAL, "`price` decimal(16,5) unsigned"},
		{ddl.TYPE_STRING, "`label` varchar(12) character set latin1 COLLATE latin1_bin NOT NULL"},
		{ddl.TYPE_BINARY, "`payload` varbinary(17)"},
		{ddl.TYPE_ENUM, "`mode` enum('A,B','O''Day','back\\\\slash')"},
		{ddl.TYPE_TIMESTAMP, "`updated_at` timestamp(6) DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6)"},
	}
	require.Len(t, table.Columns, len(want))
	require.Len(t, restored.Columns, len(want))
	for i, col := range table.Columns {
		t.Run(string(col.Name), func(t *testing.T) {
			require.Equal(t, want[i].kind, col.Type)
			require.Equal(t, want[i].sql, col.String())
			require.Equal(t, want[i].sql, restored.Columns[i].String())
		})
	}
}

func TestColumnArgsDistinguishesOmittedAndZeroScale(t *testing.T) {
	table := parseTable(t, "CREATE TABLE readings (amount DECIMAL(10,0), observed_at TIMESTAMP(0), recorded_at TIMESTAMP)")
	restored := parseTable(t, table.String())

	require.Len(t, restored.Columns, 3)
	amount, observed, recorded := restored.Columns[0], restored.Columns[1], restored.Columns[2]
	require.NotNil(t, amount.Args.Scale)
	require.Zero(t, *amount.Args.Scale)
	require.Equal(t, "`amount` decimal(10,0)", amount.String())
	require.NotNil(t, observed.Args.Scale)
	require.Zero(t, *observed.Args.Scale)
	require.Equal(t, "`observed_at` timestamp(0)", observed.String())
	require.Nil(t, recorded.Args.Scale)
	require.Equal(t, "`recorded_at` timestamp", recorded.String())
}

func TestColumnNullabilityCommentAndDefaultRoundTrip(t *testing.T) {
	table := parseTable(t, `
		CREATE TABLE items (
			id INT NOT NULL,
			quantity INT,
			updated_at TIMESTAMP(6) NULL DEFAULT NULL ON UPDATE CURRENT_TIMESTAMP(6),
			label VARCHAR(36) COLLATE utf8mb4_bin DEFAULT (UUID()) COMMENT 'It''s \\ here',
			quantity_twice INT GENERATED ALWAYS AS (quantity * 2) STORED,
			quantity_plus_one INT GENERATED ALWAYS AS (quantity + 1) VIRTUAL
		)
	`)
	restored := parseTable(t, table.String())
	for _, schema := range []*ddl.Table{table, restored} {
		require.Len(t, schema.Columns, 6)
		id, quantity, updatedAt, label := schema.Columns[0], schema.Columns[1], schema.Columns[2], schema.Columns[3]
		require.NotNil(t, id.Nullable)
		require.False(t, *id.Nullable)
		require.Equal(t, "`id` int NOT NULL", id.String())
		require.Nil(t, quantity.Nullable)
		require.Nil(t, quantity.DefaultValue)
		require.Nil(t, quantity.OnUpdateExpr)
		require.Nil(t, quantity.Generated)
		require.Nil(t, quantity.ExplicitCollation)
		require.NotNil(t, updatedAt.Nullable)
		require.True(t, *updatedAt.Nullable)
		require.Equal(t, &ddl.ColumnDefault{SQL: "NULL"}, updatedAt.DefaultValue)
		require.NotNil(t, updatedAt.OnUpdateExpr)
		require.Equal(t, "CURRENT_TIMESTAMP(6)", *updatedAt.OnUpdateExpr)
		require.Contains(t, updatedAt.String(), " NULL DEFAULT NULL ON UPDATE CURRENT_TIMESTAMP(6)")
		require.Equal(t, `It's \ here`, label.Comment)
		require.Equal(t, &ddl.ColumnDefault{SQL: "(UUID())", IsExpr: true}, label.DefaultValue)
		require.NotNil(t, label.ExplicitCollation)
		require.Equal(t, "utf8mb4_bin", *label.ExplicitCollation)
		require.Equal(t, "utf8mb4_bin", label.Collation)
		require.Contains(t, label.String(), " DEFAULT (UUID())")
		require.Contains(t, label.String(), ` COMMENT 'It''s \\ here'`)
		stored, virtual := schema.Columns[4], schema.Columns[5]
		require.NotNil(t, stored.Generated)
		require.True(t, stored.Generated.Stored)
		require.NotEmpty(t, stored.Generated.Expr)
		require.Contains(t, stored.String(), " GENERATED ALWAYS AS (")
		require.NotNil(t, virtual.Generated)
		require.False(t, virtual.Generated.Stored)
		require.NotEmpty(t, virtual.Generated.Expr)
		require.Contains(t, virtual.String(), ") VIRTUAL")
	}
}

func TestTableStringRoundTrip(t *testing.T) {
	table := parseTable(t, "CREATE TABLE `snapshot``events` ("+
		"`tenant``id` INT NOT NULL, id BIGINT UNSIGNED, event VARCHAR(20), "+
		"PRIMARY KEY (id, `tenant``id`), UNIQUE KEY uq_event (`tenant``id`, id), "+
		"KEY idx_event (event(12) DESC) INVISIBLE) DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin "+
		"PARTITION BY RANGE COLUMNS (`tenant``id`) ("+
		"PARTITION p_early VALUES LESS THAN (7), PARTITION p_later VALUES LESS THAN (MAXVALUE))")
	restored := parseTable(t, table.String())

	require.Equal(t, ddl.TableName("snapshot`events"), restored.Name)
	require.Len(t, restored.Columns, 3)
	require.Equal(t, ddl.ColumnName("tenant`id"), restored.Columns[0].Name)
	require.Equal(t, []int{1, 0}, restored.PKColumns)
	require.Equal(t, []int{1}, restored.UnsignedColumns)
	require.Nil(t, restored.Columns[1].Nullable)
	require.Equal(t, "utf8mb4_bin", restored.Columns[2].Collation)
	require.Nil(t, restored.Columns[2].ExplicitCollation)
	require.Len(t, restored.Indexes, 3)
	require.Equal(t, []string{"tenant`id", "id"}, restored.Indexes[1].Columns)
	require.Zero(t, restored.Indexes[1].NoneUnique)
	require.False(t, restored.Indexes[2].Visible)
	require.Contains(t, restored.Indexes[2].String(), "`event`(12) DESC")
	require.NotNil(t, restored.Partition)
	require.Equal(t, "RANGE COLUMNS", restored.Partition.Method)
	require.Equal(t, table.Partition.Definitions, restored.Partition.Definitions)
}

func TestTableStringEmitsInlineKeysOnce(t *testing.T) {
	table := parseTable(t, "CREATE TABLE accounts (id INT PRIMARY KEY, slug VARCHAR(20) UNIQUE)")
	restored := parseTable(t, table.String())

	require.Equal(t, []int{0}, restored.PKColumns)
	require.Nil(t, restored.Columns[0].Nullable)
	require.Len(t, restored.Indexes, 2)
	require.True(t, restored.Indexes[0].Inline)
	require.True(t, restored.Indexes[1].Inline)
}

func TestDatabaseStringCreatesAndSelectsEachSchema(t *testing.T) {
	db := &ddl.Database{Schemas: []*ddl.Schema{
		{Name: "tenant`one", Tables: []*ddl.Table{parseTable(t, "CREATE TABLE accounts (id INT)")}},
		{Name: "tenant_two", Tables: []*ddl.Table{parseTable(t, "CREATE TABLE events (id INT)")}},
	}}
	stmts, _, err := parser.New().Parse(db.String(), "", "")
	require.NoError(t, err)
	require.Len(t, stmts, 6)

	for i, schema := range db.Schemas {
		createDB, ok := stmts[3*i].(*ast.CreateDatabaseStmt)
		require.True(t, ok)
		require.Equal(t, string(schema.Name), createDB.Name.O)
		use, ok := stmts[3*i+1].(*ast.UseStmt)
		require.True(t, ok)
		require.Equal(t, string(schema.Name), use.DBName)
		createTable, ok := stmts[3*i+2].(*ast.CreateTableStmt)
		require.True(t, ok)
		require.Equal(t, string(schema.Tables[0].Name), createTable.Table.Name.O)
	}
}
