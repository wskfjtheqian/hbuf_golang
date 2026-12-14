package doris

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/canal"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

// GetPartitionType 查询该表是否拥有 RANGE 类型的分区，并找出分区键 (COLUMN_NAME)
func (d *Doris) GetPartitionType(ctx context.Context, schema canal.SchemaName, table canal.TableName) (string, error) {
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

// alterApplied 判断日志中的 ALTER 是否已应用到目标表：解析 ALTER 后的完整建表
// SQL 得到列名集合，与目标表 information_schema 的实际列集合比对，一致视为已应用。
// 只比较列集合（不比较顺序与类型）：Doris 的 ALTER ADD COLUMN 不支持位置（追加
// 末尾）且唯一键模型会重排 key 列，顺序不可作为依据；MODIFY 等不改变列集合的
// 动作归为已应用（重复执行亦无副作用）。隐藏列（__ 前缀）不计入比对。
// 解析/查询失败返回 false（保守照常执行）。
func (d *Doris) alterApplied(ctx context.Context, srcSchema, table, createSql string) bool {
	stmts, _, err := d.parser.Parse(createSql, "", "")
	if err != nil {
		return false
	}
	create := canal.ParseCreateTable(stmts)
	if create == nil {
		return false
	}
	want := make(map[string]struct{}, len(create.Columns))
	for _, col := range create.Columns {
		want[strings.ToLower(col.Name)] = struct{}{}
	}
	db := d.db.Load()
	if db == nil {
		return false
	}
	rows, err := db.QueryContext(ctx,
		"SELECT column_name FROM information_schema.columns WHERE table_schema = ? AND table_name = ?",
		d.targetSchema(srcSchema), table)
	if err != nil {
		return false
	}
	defer rows.Close()
	got := make(map[string]struct{}, len(want))
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false
		}
		if strings.HasPrefix(name, "__") {
			continue // Doris 内部隐藏列（如 __DORIS_DELETE_SIGN__）不计入比对。
		}
		got[strings.ToLower(name)] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return false
	}
	if len(got) != len(want) {
		return false
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			return false
		}
	}
	return true
}

// CreateLogRecord 创建 CDC 记录表。
func (d *Doris) CreateLogRecord(ctx context.Context) error {
	schema := d.quotedRecordSchema()
	_, err := d.retry(ctx, func(ctx context.Context) (sql.Result, error) {
		db := d.db.Load()
		if db == nil {
			return nil, herror.NewError("not find database config")
		}
		return db.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS "+schema)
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
			CREATE TABLE IF NOT EXISTS `+schema+`.log_position (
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
			CREATE TABLE IF NOT EXISTS `+schema+`.log_table (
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
func (c *Doris) WaitSchemaChangeComplete(ctx context.Context, schema canal.SchemaName, table canal.TableName) error {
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
	// 按字典序返回：与 canal 端一致，遍历顺序可确定。
	query := "SELECT SCHEMA_NAME FROM INFORMATION_SCHEMA.SCHEMATA ORDER BY SCHEMA_NAME"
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
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, herror.Wrap(err)
			}
			schemas = append(schemas, &ddl.Schema{Name: name, Map: make(map[string]*ddl.Table)})
		}
		if err := rows.Err(); err != nil {
			return nil, herror.Wrap(err)
		}
		return schemas, nil
	})
}

func (d *Doris) GetTableList(ctx context.Context, schemas ...canal.SchemaName) ([]*ddl.Table, error) {
	if len(schemas) == 0 {
		return []*ddl.Table{}, nil
	}
	tables := make([]*ddl.Table, 0)
	for _, schema := range schemas {
		names, err := d.getTableNames(ctx, schema)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			table, err := d.GetTable(ctx, schema, name)
			if err != nil {
				return nil, err
			}
			if table != nil {
				tables = append(tables, table)
			}
		}
	}
	return tables, nil
}

// getTableNames 查询指定库下的全部表名。
func (d *Doris) getTableNames(ctx context.Context, schema canal.SchemaName) ([]canal.TableName, error) {
	// 按字典序返回：与 canal 端一致，遍历顺序可确定。
	query := "SELECT TABLE_NAME FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME"
	return d.retry(ctx, func(ctx context.Context) ([]canal.TableName, error) {
		db := d.db.Load()
		if db == nil {
			return nil, herror.NewError("not find database config")
		}

		rows, err := db.QueryContext(ctx, query, string(schema))
		if err != nil {
			return nil, herror.Wrap(err)
		}
		defer rows.Close()

		tables := make([]canal.TableName, 0)
		for rows.Next() {
			var table canal.TableName
			if err := rows.Scan(&table); err != nil {
				return nil, herror.Wrap(err)
			}
			tables = append(tables, table)
		}
		if err := rows.Err(); err != nil {
			return nil, herror.Wrap(err)
		}
		return tables, nil
	})
}

func (d *Doris) GetTable(ctx context.Context, schema canal.SchemaName, table canal.TableName) (*ddl.Table, error) {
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
		var name canal.TableName
		var create string
		if err := rows.Scan(&name, &create); err != nil {
			return nil, herror.Wrap(err)
		}

		stmt, _, err := d.parser.Parse(create, "", "")
		if err != nil {
			return nil, herror.Wrap(err)
		}
		return canal.ParseTable(string(name), stmt), nil
	})
}
