package doris_test

import (
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/doris"
)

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
		schemas []ddl.SchemaName
		want    []string
	}{
		{name: "no schemas"},
		{name: "one schema", schemas: []ddl.SchemaName{"mysql"}, want: []string{"user"}},
		{name: "multiple schemas", schemas: []ddl.SchemaName{"mysql", "information_schema"}, want: []string{"user", "schemata"}},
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

	const instanceID ddl.InstanceId = 1
	const tableName ddl.TableName = "orders"
	schema := ddl.SchemaName("test_add_log_table_" + rand.Text())

	snapshots := []struct {
		create string
		column ddl.ColumnName
		gtid   string
	}{
		{create: "CREATE TABLE orders (order_id BIGINT NOT NULL)", column: "order_id", gtid: rand.Text()},
		{create: "CREATE TABLE orders (customer_id BIGINT NOT NULL)", column: "customer_id", gtid: rand.Text()},
	}
	for _, snapshot := range snapshots {
		if err := d.SaveLogTable(ctx, instanceID, schema, tableName, snapshot.gtid, snapshot.create); err != nil {
			t.Fatalf("write snapshot for column %q: %v", snapshot.column, err)
		}
	}
	for _, snapshot := range snapshots {
		table, err := d.ReadLogTable(ctx, instanceID, schema, tableName, snapshot.gtid)
		if err != nil {
			t.Fatalf("read snapshot: %v", err)
		}
		if table == nil || table.Name != tableName || len(table.Columns) != 1 || table.Columns[0].Name != snapshot.column {
			t.Fatalf("expected snapshot for %s with column %q, got %#v", tableName, snapshot.column, table)
		}
	}
	table, err := d.ReadLogTable(ctx, instanceID, schema, tableName, "missing_gtid")
	if err != nil || table != nil {
		t.Fatalf("expected no snapshot for unknown GTID, got table %#v, error %v", table, err)
	}
}

func TestDoris_SaveAndReadLogPosition(t *testing.T) {
	d := newDorisConn(t)
	ctx := t.Context()
	if err := d.CreateLogRecord(ctx); err != nil {
		t.Fatalf("create CDC record tables: %v", err)
	}

	instanceID := ddl.InstanceId(time.Now().UnixNano())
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
