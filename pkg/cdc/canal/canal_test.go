package canal_test

import (
	"testing"

	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/canal"
)

const (
	defaultMysqlHost = "127.0.0.1:3406"
	defaultDorisHost = "127.0.0.1:9130"
	defaultLoadURL   = "http://127.0.0.1:8140/"
	defaultMysqlUser = "root"
	defaultMysqlPass = "123456"
	defaultDorisUser = "admin"
	defaultDorisPass = ""
)

func getCanal(t *testing.T) *canal.Canal {
	c := canal.NewCanal(t.Context())
	err := c.SetConfig(t.Context(), &canal.Config{
		Host:      defaultMysqlHost,
		User:      defaultMysqlUser,
		Password:  defaultMysqlPass,
		Flavor:    "mariadb",
		TLSConfig: nil,
		ServerID:  1212,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCanal_GetMasterGTIDSet(t *testing.T) {
	c := getCanal(t)
	set, err := c.GetMasterGTIDSet(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Log(set.String())
}

func TestCanal_GetDatabase(t *testing.T) {
	c := getCanal(t)
	db, err := c.GetDatabase(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Log(db)
}

func TestCanal_GetSchemaList(t *testing.T) {
	c := getCanal(t)
	schemas, err := c.GetSchemaList(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Log(schemas)
}

func TestCanal_GetTableList(t *testing.T) {
	c := getCanal(t)
	tables, err := c.GetTableList(t.Context(), "game_usa")
	if err != nil {
		t.Fatal(err)
	}
	t.Log(tables)
}

func TestCanal_Sync(t *testing.T) {
	c := getCanal(t)
	gtidSet, err := c.GetMasterGTIDSet(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c.SetEventHandler(canal.NewLogEvent())

	database, err := c.GetDatabase(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c.SetDatabase(database)

	err = c.StartFromGTID(gtidSet)
	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-t.Context().Done():
	}
}
