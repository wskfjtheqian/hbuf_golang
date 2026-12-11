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
		// 断点进度：上次 dump 中途退出时已完成的表跳过重新全量（数据已落日志/Doris），
		// 仅对剩余表 dump；增量续传从进度里最旧的快照位点开始（见 Dump 完成处）。
		progress := loadDumpProgress(cfg.LogDir, cfg.InstanceId)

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
				if !c.FilterTable(table.Name) || progress.has(schema.Name, table.Name) {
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
				if !c.FilterTable(table.Name) || progress.has(schema.Name, table.Name) {
					continue
				}

				if err = c.dumpRows(ctx, schema.Name, table, gtidSet, batchSize); err != nil {
					return err
				}
				// 每张表完成后立即落盘进度：重启后该表跳过重新全量。
				if err = progress.mark(cfg.LogDir, cfg.InstanceId, schema.Name, table.Name, gtidSet.String()); err != nil {
					return herror.Wrap(err)
				}
			}
		}
		if _, err = c.db.ExecContext(ctx, "COMMIT"); err != nil {
			return herror.Wrap(err)
		}

		// 增量起点取进度里最旧的快照位点：断点续传轮已完成表的位点早于本次快照，
		// 从最旧位点重放可补齐已完成表在两次快照之间的变更（重复区间幂等）。
		// 必须先于 DumpDone 标记落盘：标记文件的位点即消费端持久化的首个位点，若以
		// 本次快照位点落盘而增量从最旧位点重放，两者之间的窗口期重启会丢失区间。
		// 解析失败返回错误（而非静默降级）：否则已完成表在两次快照间的变更无任何
		// 机制补齐，数据静默缺失。
		if progress.MinGTID != "" {
			set, e := gomysql.ParseGTIDSet(cfg.Flavor, progress.MinGTID)
			if e != nil {
				return herror.Wrap(e)
			}
			gtidSet = set
		}

		// dump 完整落盘后再写入完成标记：消费端只有消费到该标记才持久化位点，
		// dump 中途退出重启时位点仍为空，重新全量而不依赖位点跳过，避免历史数据缺失。
		c.eventHandler.AppendDumpDone()
		if err = c.eventHandler.Sync(gtidSet, true); err != nil {
			return herror.Wrap(err)
		}

		c.SetGTID(gtidSet)
		c.SetDatabase(database)
		removeDumpProgress(cfg.LogDir, cfg.InstanceId)
		hlog.Info(ctx, "dump done, instance %d position %s", cfg.InstanceId, gtidSet)
	} else {
		// 位点已恢复（dump 曾完整完成）：清理崩溃窗口残留的进度文件，避免未来
		// 重建全量（清位点）时残留进度误跳过所有表。
		removeDumpProgress(cfg.LogDir, cfg.InstanceId)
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
