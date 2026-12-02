package doris

import (
	"bytes"
	"context"
	"strconv"

	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/canal"
	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/htime"
)

// SaveLogTable 保存指定 GTID 对应的表结构快照。
func (d *Doris) SaveLogTable(ctx context.Context, instanceId ddl.InstanceId, schema ddl.SchemaName, table ddl.TableName, gtid string, create string) error {
	columns := []string{"instance_id", "schema_name", "table_name", "create_schema", "gtid", "updated_at", "__op"}
	values := bytes.Buffer{}
	values.WriteString(strconv.FormatUint(uint64(instanceId), 10))
	values.WriteString(",")

	values.WriteString(string(schema))
	values.WriteString(",")

	values.WriteString(string(table))
	values.WriteString(",")

	values.WriteString(create)
	values.WriteString(",")

	values.WriteString(gtid)
	values.WriteString(",")

	values.WriteString(htime.NowTime().Format("2006-01-02T15:04:05.999"))
	values.WriteString(",")

	values.WriteString("1")

	_, err := d.retry(ctx, func(ctx context.Context) (int, error) {
		return 0, d.StreamLoad(ctx, "cdc_record", "log_table", columns, &values)
	})
	return err
}

// ReadLogTable 读取指定 GTID 对应的表结构快照。
func (d *Doris) ReadLogTable(ctx context.Context, instanceId ddl.InstanceId, schema ddl.SchemaName, table ddl.TableName, gtid string) (*ddl.Table, error) {
	query := "SELECT create_schema FROM cdc_record.log_table WHERE instance_id = ? AND schema_name = ? AND table_name = ? AND gtid = ?"
	return d.retry(ctx, func(ctx context.Context) (*ddl.Table, error) {
		db := d.db.Load()
		if db == nil {
			return nil, herror.NewError("not find database config")
		}

		rows, err := db.QueryContext(ctx, query, instanceId, schema, table, gtid)
		if err != nil {
			return nil, herror.Wrap(err)
		}
		defer rows.Close()
		if !rows.Next() {
			return nil, nil
		}

		var create string
		err = rows.Scan(&create)
		if err != nil {
			return nil, herror.Wrap(err)
		}

		stmt, _, err := d.parser.Parse(create, "", "")
		if err != nil {
			return nil, err
		}
		return canal.ParseTable(table, stmt), nil
	})
}

// SaveLogPosition 保存指定实例的 GTID 位点。
func (d *Doris) SaveLogPosition(ctx context.Context, instanceId ddl.InstanceId, gtid string) error {
	columns := []string{"instance_id", "gtid", "updated_at", "__op"}
	values := bytes.Buffer{}
	values.WriteString(strconv.FormatUint(uint64(instanceId), 10))
	values.WriteString(",")

	values.WriteString(gtid)
	values.WriteString(",")

	values.WriteString(htime.NowTime().Format("2006-01-02T15:04:05.999"))
	values.WriteString(",")

	values.WriteString("1")

	_, err := d.retry(ctx, func(ctx context.Context) (int, error) {
		return 0, d.StreamLoad(ctx, "cdc_record", "log_position", columns, &values)
	})
	return err
}

// ReadLogPosition 读取指定实例的 GTID 位点，无记录时返回空字符串。
func (d *Doris) ReadLogPosition(ctx context.Context, instanceId ddl.InstanceId) (string, error) {
	query := "SELECT gtid FROM cdc_record.log_position WHERE instance_id = ? "
	return d.retry(ctx, func(ctx context.Context) (string, error) {
		db := d.db.Load()
		if db == nil {
			return "", herror.NewError("not find database config")
		}

		rows, err := db.QueryContext(ctx, query, instanceId)
		if err != nil {
			return "", herror.Wrap(err)
		}
		defer rows.Close()
		if !rows.Next() {
			return "", nil
		}

		var id string
		err = rows.Scan(&id)
		if err != nil {
			return "", herror.Wrap(err)
		}
		return id, nil
	})
}

// WaitLoadStreamComplete 等待所有日志完成写入到Doris
func (d *Doris) WaitLoadStreamComplete(ctx context.Context) error {

	return nil
}
