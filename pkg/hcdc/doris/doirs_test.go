package doris_test

import (
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/go-mysql-org/go-mysql/mysql"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/canal"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/doris"
)

// mustGTIDSet 解析 MySQL 格式 GTID 集合，失败即终止测试。
func mustGTIDSet(t *testing.T, s string) mysql.GTIDSet {
	t.Helper()
	set, err := mysql.ParseMysqlGTIDSet(s)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func newDorisConn(t *testing.T) *doris.Doris {
	ret := doris.NewDoris(t.Context())
	ret.SetConfig(t.Context(), &doris.Config{
		Host:              "localhost:9430",
		Username:          "root",
		Password:          "",
		LoadURL:           "http://127.0.0.1:8440/",
		SchemaPrefix:      "",
		MaxBadConnRetries: 10,
	})
	return ret
}

func TestDoris_GetTableList(t *testing.T) {
	d := newDorisConn(t)
	for _, tt := range []struct {
		name    string
		schemas []canal.SchemaName
		want    []string
	}{
		{name: "no schemas"},
		{name: "one schema", schemas: []canal.SchemaName{"mysql"}, want: []string{"user"}},
		{name: "multiple schemas", schemas: []canal.SchemaName{"mysql", "information_schema"}, want: []string{"user", "schemata"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tables, err := d.GetTableList(t.Context(), tt.schemas...)
			if err != nil {
				t.Fatal(err)
			}
			if len(tt.schemas) == 0 && len(tables) != 0 {
				t.Fatalf("got %d tables without a schema filter, want 0", len(tables))
			}

			names := make(map[string]bool, len(tables))
			for _, table := range tables {
				names[strings.ToLower(string(table.Name))] = true
			}
			for _, name := range tt.want {
				if !names[name] {
					t.Errorf("missing table %q", name)
				}
			}
		})
	}
}

func TestDoris_GetTable(t *testing.T) {
	d := newDorisConn(t)
	t.Run("view", func(t *testing.T) {
		table, err := d.GetTable(t.Context(), "mysql", "user")
		if err != nil {
			t.Fatal(err)
		}
		if table != nil {
			t.Fatalf("expected no table metadata for a view, got %q", table.Name)
		}
	})
	t.Run("base table", func(t *testing.T) {
		table, err := d.GetTable(t.Context(), "mysql", "global_priv")
		if err != nil {
			t.Fatal(err)
		}
		if table == nil || table.Name != "global_priv" || len(table.Columns) == 0 {
			t.Fatalf("expected global_priv table metadata, got %#v", table)
		}
	})
}

func TestDoris_GetColumnList(t *testing.T) {
	d := newDorisConn(t)
	num, err := d.GetReplicationNum(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Log("replication num:", num)
}

func TestDoris_CreateCDCRecord(t *testing.T) {
	d := newDorisConn(t)
	err := d.CreateLogRecord(t.Context())
	if err != nil {
		t.Fatal(err)
	}
}

func TestDoris_SaveAndReadLogTable(t *testing.T) {
	d := newDorisConn(t)
	ctx := t.Context()
	if err := d.CreateLogRecord(ctx); err != nil {
		t.Fatalf("create CDC record tables: %v", err)
	}

	const instanceID canal.InstanceId = 1
	schema := canal.SchemaName("test_add_log_table_" + rand.Text())

	snapshots := []struct {
		table  canal.TableName
		create string
		column canal.ColumnName
		gtid   string
	}{
		{table: "orders", create: "CREATE TABLE orders (order_id BIGINT NOT NULL)", column: "order_id", gtid: "3e11fa47-71ca-11e1-9e33-c80aa9429562:1"},
		{table: "orders", create: "CREATE TABLE orders (customer_id BIGINT NOT NULL)", column: "customer_id", gtid: "3e11fa47-71ca-11e1-9e33-c80aa9429562:2"},
		{table: "users", create: "CREATE TABLE users (user_id BIGINT NOT NULL)", column: "user_id", gtid: "3e11fa47-71ca-11e1-9e33-c80aa9429562:2"},
	}
	for _, snapshot := range snapshots {
		if err := d.SaveLogTable(ctx, instanceID, schema, snapshot.table, snapshot.gtid, snapshot.create); err != nil {
			t.Fatalf("write snapshot for column %q: %v", snapshot.column, err)
		}
	}

	check := func(database *ddl.Database, table string, column string) {
		t.Helper()
		if database == nil || database.Map == nil {
			t.Fatalf("database = %#v", database)
		}
		schemaObj := database.Map[string(schema)]
		if schemaObj == nil || schemaObj.Map == nil {
			t.Fatalf("schema %s not found in %#v", schema, database.Map)
		}
		tbl := schemaObj.Map[table]
		if tbl == nil || len(tbl.Columns) != 1 || tbl.Columns[0].Name != column {
			t.Fatalf("expected %s with column %q, got %#v", table, column, tbl)
		}
	}

	// 位点 1-2：orders 取最新快照（customer_id），users 取 1-2 快照（user_id）。
	database, err := d.ReadLogDatabase(ctx, instanceID, mustGTIDSet(t, "3e11fa47-71ca-11e1-9e33-c80aa9429562:1-2"))
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	check(database, "orders", "customer_id")
	check(database, "users", "user_id")

	// 位点 1：orders 回退到更早快照（order_id），users 无快照。
	database, err = d.ReadLogDatabase(ctx, instanceID, mustGTIDSet(t, "3e11fa47-71ca-11e1-9e33-c80aa9429562:1"))
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	check(database, "orders", "order_id")
	if s := database.Map[string(schema)]; s.Map["users"] != nil {
		t.Fatalf("expected no users snapshot before 1-2, got %#v", s.Map["users"])
	}

	// 无任何快照的库：返回空库结构（该库不在 Map 中）。
	missingSchema := "missing_schema_" + rand.Text()
	database, err = d.ReadLogDatabase(ctx, instanceID, mustGTIDSet(t, "3e11fa47-71ca-11e1-9e33-c80aa9429562:1-2"))
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if database == nil || database.Map == nil {
		t.Fatalf("database = %#v", database)
	}
	if database.Map[missingSchema] != nil {
		t.Fatalf("expected no snapshot for unknown schema, got %#v", database.Map[missingSchema])
	}
}

func TestDoris_SaveAndReadLogPosition(t *testing.T) {
	d := newDorisConn(t)
	ctx := t.Context()
	if err := d.CreateLogRecord(ctx); err != nil {
		t.Fatalf("create CDC record tables: %v", err)
	}

	instanceID := canal.InstanceId(time.Now().UnixNano())
	got, err := d.ReadLogPosition(ctx, instanceID)
	if err != nil || got != "" {
		t.Fatalf("read unsaved position: got %q, error %v", got, err)
	}

	for _, want := range []string{
		"3e11fa47-71ca-11e1-9e33-c80aa9429562:1",
		"3e11fa47-71ca-11e1-9e33-c80aa9429562:1-2",
	} {
		if err := d.SaveLogPosition(ctx, instanceID, want); err != nil {
			t.Fatalf("save position %q: %v", want, err)
		}
		got, err := d.ReadLogPosition(ctx, instanceID)
		if err != nil || got != want {
			t.Fatalf("read position: got %q, want %q, error %v", got, want, err)
		}
	}
}
