package canal

import (
	"context"
	"strings"

	gomysql "github.com/go-mysql-org/go-mysql/mysql"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hutl"
)

// Dump 全量同步：快照事务内读取所有库表数据，按位点分批写入日志文件。
func (c *Canal) Dump(ctx context.Context) error {
	cfg := c.cfg.Load()
	if cfg == nil {
		return herror.NewError("config is nil")
	}

	if c.db == nil {
		var err error
		if c.db, err = c.openDB(cfg); err != nil {
			return herror.Wrap(err)
		}
	}

	if c.SyncedGTIDSet().IsEmpty() {
		_, err := c.db.ExecContext(ctx, "SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ")
		if err != nil {
			return herror.Wrap(err)
		}
		defer func() {
			if err != nil {
				if _, err = c.db.ExecContext(ctx, "ROLLBACK"); err != nil {
					hlog.Error(ctx, "rollback failed: %v", err)
				}
			}
		}()

		if _, err = c.db.ExecContext(ctx, "START TRANSACTION WITH CONSISTENT SNAPSHOT"); err != nil {
			return herror.Wrap(err)
		}

		var gtidSet gomysql.GTIDSet
		gtidSet, err = c.GetMasterGTIDSet(ctx)
		if err != nil {
			return err
		}

		database, err := c.GetDatabase(ctx)
		if err != nil {
			return err
		}

		batchSize := cfg.BatchSize
		if batchSize <= 0 {
			batchSize = 10000
		}
		for _, schema := range database.Schema {
			if !c.FilterSchema(schema.Name) {
				continue
			}
			for _, table := range schema.Table {
				if !c.FilterTable(table.Name) {
					continue
				}

				c.eventHandler.AppendCreateTable(schema.Name, table)
			}
		}

		for _, schema := range database.Schema {
			if !c.FilterSchema(schema.Name) {
				continue
			}
			for _, table := range schema.Table {
				if !c.FilterTable(table.Name) {
					continue
				}

				if err = c.dumpRows(ctx, schema.Name, table, gtidSet, batchSize); err != nil {
					return err
				}
			}
		}
		if _, err = c.db.ExecContext(ctx, "COMMIT"); err != nil {
			return herror.Wrap(err)
		}

		// dump 完整落盘后再写入完成标记：消费端只有消费到该标记才持久化快照位点，
		// dump 中途退出重启时位点仍为空，重新全量而不依赖位点跳过，避免历史数据缺失。
		c.eventHandler.AppendDumpDone()
		if err = c.eventHandler.Sync(gtidSet, true); err != nil {
			return herror.Wrap(err)
		}

		c.SetGTID(gtidSet)
		c.SetDatabase(database)
		hlog.Info(ctx, "dump done, instance %d position %s", cfg.InstanceId, gtidSet)
	}
	return nil
}

// dumpRows 流式读取全表并按批写入日志文件（每批一个文件，位点为快照位点）：
func (c *Canal) dumpRows(ctx context.Context, schema string, table *ddl.Table, gtidSet gomysql.GTIDSet, batchSize int) error {
	quoted := hutl.Slice(table.Columns, func(i int, v ddl.Column) string { return "`" + v.Name + "`" })

	query := "SELECT " + strings.Join(quoted, ", ") + " FROM `" + schema + "`.`" + table.Name + "`"
	rows, err := c.db.QueryContext(ctx, query)
	if err != nil {
		return herror.Wrap(err)
	}
	defer rows.Close()

	columns := columnsToStrings(table)
	batch := hutl.NewBatchProcess(batchSize, func(batch [][]string) error {
		c.eventHandler.AppendInsert(schema, table.Name, columns, batch)
		return c.eventHandler.Sync(gtidSet, true)
	})

	for rows.Next() {
		values := make([]any, len(quoted))
		scanArgs := make([]any, len(values))
		for i := range values {
			scanArgs[i] = &values[i]
		}
		if err := rows.Scan(scanArgs...); err != nil {
			_ = rows.Close()
			return herror.Wrap(err)
		}

		row := rowToStrings(table, values)
		if err := batch.AddData(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return herror.Wrap(err)
	}
	return batch.Finish()
}
