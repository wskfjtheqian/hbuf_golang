package doris

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

// GetPartitionType 查询该表是否拥有 RANGE 类型的分区，并找出分区键 (COLUMN_NAME)
func (d *Doris) GetPartitionType(ctx context.Context, schema ddl.SchemaName, table ddl.TableName) (string, error) {
	query := `SELECT PARTITION_METHOD FROM INFORMATION_SCHEMA.PARTITIONS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? LIMIT 1;`
	return d.retry(ctx, func(ctx context.Context) (string, error) {
		db := d.db.Load()
		if db == nil {
			return "", herror.NewError("not find database config")
		}
		rows, err := db.QueryContext(ctx, query, string(schema), string(table))
		if err != nil {
			return "", herror.Wrap(err)
		}
		defer rows.Close()
		for rows.Next() {
			var partitionMethod *string
			err := rows.Scan(&partitionMethod)
			if err != nil {
				return "", herror.Wrap(err)
			}
			if partitionMethod != nil {
				return *partitionMethod, nil
			}
		}
		return "", nil
	})
}

// CreateLogRecord 创建 CDC 记录表。
func (d *Doris) CreateLogRecord(ctx context.Context) error {
	_, err := d.retry(ctx, func(ctx context.Context) (sql.Result, error) {
		db := d.db.Load()
		if db == nil {
			return nil, herror.NewError("not find database config")
		}
		return db.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS cdc_record")
	})
	if err != nil {
		return err
	}

	_, err = d.retry(ctx, func(ctx context.Context) (sql.Result, error) {
		db := d.db.Load()
		if db == nil {
			return nil, herror.NewError("not find database config")
		}
		return db.ExecContext(ctx, `
			CREATE TABLE IF NOT EXISTS cdc_record.log_position (
				instance_id BIGINT NOT NULL COMMENT '实例ID',
				gtid VARCHAR(60) NOT NULL DEFAULT '' COMMENT 'GTID 集合',
			    updated_at DATETIME NOT NULL COMMENT '更新时间'
			)UNIQUE KEY(instance_id)
			DISTRIBUTED BY HASH(instance_id) BUCKETS 10
			PROPERTIES (
				"replication_num" = "1"
			)
       `)
	})
	if err != nil {
		return err
	}
	num, err := d.GetReplicationNum(ctx)
	if err != nil {
		return err
	}
	_, err = d.retry(ctx, func(ctx context.Context) (sql.Result, error) {
		db := d.db.Load()
		if db == nil {
			return nil, herror.NewError("not find database config")
		}
		return db.ExecContext(ctx, `
			CREATE TABLE IF NOT EXISTS cdc_record.log_table (
				instance_id BIGINT NOT NULL COMMENT '实例ID',
				schema_name VARCHAR(128) NOT NULL COMMENT '源库名',
				table_name VARCHAR(128) NOT NULL COMMENT '源表名',
				gtid VARCHAR(60) NOT NULL DEFAULT '' COMMENT 'GTID 集合',
				create_schema TEXT NOT NULL COMMENT '列结构快照（TableInfo）',
				updated_at DATETIME NOT NULL COMMENT '更新时间'
			) UNIQUE KEY(instance_id, schema_name, table_name, gtid)
			DISTRIBUTED BY HASH(instance_id) BUCKETS 10
			PROPERTIES (
				"replication_num" = "`+strconv.Itoa(num)+`",
				"enable_unique_key_merge_on_write" = "true"
			)
       `)
	})
	if err != nil {
		return err
	}
	return nil
}

// WaitSchemaChangeComplete 等待 Schema Change 完成。
func (c *Doris) WaitSchemaChangeComplete(ctx context.Context, schema ddl.SchemaName, table ddl.TableName) error {
	db := c.db.Load()
	if db == nil {
		return herror.NewError("not find database")
	}
	query := fmt.Sprintf("SHOW ALTER TABLE COLUMN FROM `%s` WHERE TableName = '%s' ORDER BY CreateTime DESC LIMIT 1", schema, table)

	hlog.Info(ctx, "waitSchemaChangeComplete: %s", query)
	maxRetries := 300 // 最多等 5 分钟（每次 1 秒）
	for range maxRetries {
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return herror.Wrap(err)
		}

		columns, err := rows.Columns()
		if err != nil {
			rows.Close()
			return err
		}
		maps := make(map[string]int, len(columns))
		values := make([]any, len(columns))
		for i := range values {
			values[i] = new(any)
			maps[strings.ToLower(columns[i])] = i
		}
		if !rows.Next() {
			rows.Close()
			return nil
		}

		err = rows.Scan(values...)
		if err != nil {
			rows.Close()
			return herror.Wrap(err)
		}
		rows.Close()

		stateIdx, ok := maps["state"]
		if !ok {
			return fmt.Errorf("SHOW ALTER TABLE COLUMN result missing 'state' column")
		}
		state := values[stateIdx]
		if state != nil {
			state = *state.(*any)
		}
		var stateStr string
		if state != nil {
			switch v := state.(type) {
			case []byte:
				stateStr = string(v)
			case string:
				stateStr = v
			default:
				stateStr = fmt.Sprintf("%v", state)
			}
		}

		var progressStr string
		if idx, ok := maps["progress"]; ok {
			progress := values[idx]
			if progress != nil {
				progress = *progress.(*any)
			}
			if progress != nil {
				progressStr = fmt.Sprintf("%v", progress)
			}
		}

		switch stateStr {
		case "FINISHED", "CANCELLED":
			return nil
		case "RUNNING", "PENDING", "WAITING_TXN":
			hlog.Info(ctx, "Schema Change %s, progress: %s, waiting...", stateStr, progressStr)
			time.Sleep(1 * time.Second)
		default:
			return fmt.Errorf("unknown state: %s", stateStr)
		}
	}
	return fmt.Errorf("wait schema change timeout after %d seconds", maxRetries)
}

func (d *Doris) GetSchemaList(ctx context.Context) ([]*ddl.Schema, error) {
	query := "SELECT SCHEMA_NAME FROM INFORMATION_SCHEMA.SCHEMATA"
	return d.retry(ctx, func(ctx context.Context) ([]*ddl.Schema, error) {
		db := d.db.Load()
		if db == nil {
			return nil, herror.NewError("not find database config")
		}
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return nil, herror.Wrap(err)
		}
		defer rows.Close()

		schemas := make([]*ddl.Schema, 0)
		for rows.Next() {

		}

		return schemas, nil
	})
	return nil, nil
}

func (d *Doris) GetTableList(ctx context.Context, schemas ...ddl.SchemaName) ([]*ddl.Table, error) {
	if len(schemas) == 0 {
		return []*ddl.Table{}, nil
	}
	args := make([]any, len(schemas))
	for i, schema := range schemas {
		args[i] = string(schema)
	}
	placeholders := strings.Repeat("?, ", len(args)-1) + "?"
	query := "SELECT TABLE_NAME FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_SCHEMA IN (" + placeholders + ")"
	tables, err := d.retry(ctx, func(ctx context.Context) ([]ddl.TableName, error) {
		db := d.db.Load()
		if db == nil {
			return nil, herror.NewError("not find database config")
		}

		rows, err := db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		tables := make([]ddl.TableName, 0)
		for rows.Next() {
			var table ddl.TableName
			if err := rows.Scan(&table); err != nil {
				return nil, err
			}
			tables = append(tables, table)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return tables, nil
	})
	if err != nil {
		return nil, err
	}

	for _, name := range tables {
		d.GetTable(ctx, "schema", name)
	}
	return nil, nil
}

func (d *Doris) GetTable(ctx context.Context, schema ddl.SchemaName, table ddl.TableName) (*ddl.Table, error) {
	query := "SHOW CREATE TABLE `" + string(schema) + "`.`" + string(table) + "`"
	return d.retry(ctx, func(ctx context.Context) (*ddl.Table, error) {
		db := d.db.Load()
		if db == nil {
			return nil, herror.NewError("not find database config")
		}
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return nil, herror.Wrap(err)
		}
		defer rows.Close()

		if !rows.Next() {
			return nil, rows.Err()
		}
		columns, err := rows.Columns()
		if err != nil {
			return nil, herror.Wrap(err)
		}
		// MariaDB 对视图返回 Create View 及字符集列，ddl.Table 只表示基表。
		if len(columns) >= 2 && strings.EqualFold(columns[1], "Create View") {
			return nil, nil
		}
		var name ddl.TableName
		var create string
		if err := rows.Scan(&name, &create); err != nil {
			return nil, herror.Wrap(err)
		}

		return nil, nil
	})

}
