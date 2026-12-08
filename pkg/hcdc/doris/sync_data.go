package doris

import (
	"bytes"
	"context"
	"encoding/base64"
	"strconv"

	gomysql "github.com/go-mysql-org/go-mysql/mysql"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/canal"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/htime"
)

// gtidProgress 返回 GTID 集合的进度值（所有区间终点的最大值），用于比较两个
// 位点的先后：单点 GTID（uuid:1 与 uuid:2）互不包含，Contain 无法比较大小，
// 数值进度可稳定排序（多 uuid/多 domain 场景取全局最大终点作为近似）。
func gtidProgress(set gomysql.GTIDSet) uint64 {
	switch s := set.(type) {
	case *gomysql.MysqlGTIDSet:
		var max int64
		for _, tags := range *s {
			for _, intervals := range tags {
				if n := len(intervals); n > 0 && intervals[n-1].Stop > max {
					max = intervals[n-1].Stop
				}
			}
		}
		if max < 0 {
			return 0
		}
		return uint64(max)
	case *gomysql.MariadbGTIDSet:
		var max uint64
		for _, g := range s.Sets {
			if g.SequenceNumber > max {
				max = g.SequenceNumber
			}
		}
		return max
	}
	return 0
}

// SaveLogTable 保存指定 GTID 对应的表结构快照。
func (d *Doris) SaveLogTable(ctx context.Context, instanceId canal.InstanceId, schema canal.SchemaName, table canal.TableName, gtid string, create string) error {
	columns := []string{"instance_id", "schema_name", "table_name", "create_schema_base", "gtid", "updated_at", "__op", "create_schema=from_base64(create_schema_base)"}
	values := bytes.Buffer{}
	values.WriteString(strconv.FormatUint(uint64(instanceId), 10))
	values.WriteString(",")

	values.WriteString(string(schema))
	values.WriteString(",")

	values.WriteString(string(table))
	values.WriteString(",")

	// create 语句含逗号/引号等 CSV 特殊字符，Doris StreamLoad 的 CSV 解析不支持
	// 引号转义，base64 编码后列值只含 [A-Za-z0-9+/=]，彻底避开分隔符问题。
	values.WriteString(base64.StdEncoding.EncodeToString([]byte(create)))
	values.WriteString(",")

	values.WriteString(gtid)
	values.WriteString(",")

	values.WriteString(htime.NowTime().Format("2006-01-02T15:04:05.999"))
	values.WriteString(",")

	values.WriteString("1")

	_, err := d.retry(ctx, func(ctx context.Context) (int, error) {
		return 0, d.StreamLoad(ctx, instanceId, "cdc_record", "log_table", columns, &values)
	})
	return err
}

// ReadLogDatabase 读取指定 GTID 对应的库结构快照：结构只在变化时保存（并非每个
// 位点都有记录），对每张表找出小于或等于 gtid 的最新快照，按库重建完整表结构。
// GTID 大小用集合包含关系在应用层判断（字符串无法直接比较），无法解析的位点按
// 不可比处理。无任何快照时返回空库结构（canal 端会回退动态获取）。
func (d *Doris) ReadLogDatabase(ctx context.Context, instanceId canal.InstanceId, gtid gomysql.GTIDSet) (*ddl.Database, error) {
	query := "SELECT schema_name, table_name, create_schema, gtid, updated_at FROM cdc_record.log_table WHERE instance_id = ?"
	return d.retry(ctx, func(ctx context.Context) (*ddl.Database, error) {
		db := d.db.Load()
		if db == nil {
			return nil, herror.NewError("not find database config")
		}
		rows, err := db.QueryContext(ctx, query, instanceId)
		if err != nil {
			return nil, herror.Wrap(err)
		}
		defer rows.Close()

		type snapshot struct {
			table  string
			create string
			set    gomysql.GTIDSet
			at     string
		}
		chosen := make(map[string]map[string]*snapshot)
		for rows.Next() {
			var schema, table, create, snapGtid, updatedAt string
			if err := rows.Scan(&schema, &table, &create, &snapGtid, &updatedAt); err != nil {
				return nil, herror.Wrap(err)
			}
			set := parseGTIDSet(snapGtid)
			// 快照位点晚于目标位点（或不可比）时跳过；其余候选选位点最晚的一条。
			if set == nil || gtid == nil || !gtid.Contain(set) {
				continue
			}
			byTable := chosen[schema]
			if byTable == nil {
				byTable = make(map[string]*snapshot)
				chosen[schema] = byTable
			}
			// 单点 GTID（如 uuid:1 与 uuid:2）互不包含，Contain 无法比较先后，
			// 用进度值（最大区间终点）比较新旧，同进度按 updated_at 兜底。
			cur := byTable[table]
			if cur == nil || gtidProgress(set) > gtidProgress(cur.set) ||
				(gtidProgress(set) == gtidProgress(cur.set) && updatedAt > cur.at) {
				byTable[table] = &snapshot{table: table, create: create, set: set, at: updatedAt}
			}
		}
		if err := rows.Err(); err != nil {
			return nil, herror.Wrap(err)
		}

		// 还原每张表的 CREATE TABLE 语句并按库重建结构。
		database := &ddl.Database{Schema: make([]*ddl.Schema, 0, len(chosen)), Map: make(map[string]*ddl.Schema, len(chosen))}
		for schema, byTable := range chosen {
			schemaObj := &ddl.Schema{Name: schema, Table: make([]*ddl.Table, 0, len(byTable)), Map: make(map[string]*ddl.Table, len(byTable))}
			for table, snap := range byTable {
				stmts, _, err := d.parser.Parse(snap.create, "", "")
				if err != nil {
					return nil, herror.Wrap(err)
				}
				if t := canal.ParseTable(table, stmts); t != nil {
					schemaObj.Table = append(schemaObj.Table, t)
					schemaObj.Map[t.Name] = t
				}
			}
			if len(schemaObj.Table) > 0 {
				database.Schema = append(database.Schema, schemaObj)
				database.Map[schema] = schemaObj
			}
		}
		return database, nil
	})
}

// SaveLogPosition 保存指定实例的 GTID 位点。
func (d *Doris) SaveLogPosition(ctx context.Context, instanceId canal.InstanceId, gtid string) error {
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
		return 0, d.StreamLoad(ctx, instanceId, "cdc_record", "log_position", columns, &values)
	})
	return err
}

// ReadLogPosition 读取指定实例的 GTID 位点，无记录时返回空字符串。
func (d *Doris) ReadLogPosition(ctx context.Context, instanceId canal.InstanceId) (string, error) {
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
			if err := rows.Err(); err != nil {
				return "", herror.Wrap(err)
			}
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

// SnapshotStat 单个库的建表快照统计。
type SnapshotStat struct {
	SchemaName string `json:"schemaName"` // 源库名
	TableCount int64  `json:"tableCount"` // 快照表数（去重后的表数量）
	RowCount   int64  `json:"rowCount"`   // 快照记录数（含历史版本）
	LatestAt   string `json:"latestAt"`   // 最新快照时间
}

// ReadLogSnapshots 返回指定实例按库聚合的建表快照统计（快照表数、记录数与最新
// 快照时间），供监控面板展示；instanceId 为 0 时汇总全部实例，无记录时返回空列表。
func (d *Doris) ReadLogSnapshots(ctx context.Context, instanceId canal.InstanceId) ([]SnapshotStat, error) {
	query := "SELECT schema_name, COUNT(DISTINCT table_name), COUNT(*), MAX(updated_at) FROM cdc_record.log_table WHERE instance_id = ? GROUP BY schema_name ORDER BY schema_name"
	args := []any{instanceId}
	if instanceId == 0 {
		query = "SELECT schema_name, COUNT(DISTINCT table_name), COUNT(*), MAX(updated_at) FROM cdc_record.log_table GROUP BY schema_name ORDER BY schema_name"
		args = nil
	}
	return d.retry(ctx, func(ctx context.Context) ([]SnapshotStat, error) {
		db := d.db.Load()
		if db == nil {
			return nil, herror.NewError("not find database config")
		}
		rows, err := db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, herror.Wrap(err)
		}
		defer rows.Close()

		list := make([]SnapshotStat, 0)
		for rows.Next() {
			var stat SnapshotStat
			if err := rows.Scan(&stat.SchemaName, &stat.TableCount, &stat.RowCount, &stat.LatestAt); err != nil {
				return nil, herror.Wrap(err)
			}
			list = append(list, stat)
		}
		if err := rows.Err(); err != nil {
			return nil, herror.Wrap(err)
		}
		return list, nil
	})
}

// PositionRow 位点表记录。
type PositionRow struct {
	InstanceId canal.InstanceId `json:"instanceId"` // 源实例 ID
	Gtid       string           `json:"gtid"`       // 已持久化 GTID
}

// ReadLogPositions 返回全部实例的持久化位点列表（按实例 ID 升序），无记录时
// 返回空列表。
func (d *Doris) ReadLogPositions(ctx context.Context) ([]PositionRow, error) {
	query := "SELECT instance_id, gtid FROM cdc_record.log_position ORDER BY instance_id"
	return d.retry(ctx, func(ctx context.Context) ([]PositionRow, error) {
		db := d.db.Load()
		if db == nil {
			return nil, herror.NewError("not find database config")
		}
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return nil, herror.Wrap(err)
		}
		defer rows.Close()

		list := make([]PositionRow, 0)
		for rows.Next() {
			var row PositionRow
			if err := rows.Scan(&row.InstanceId, &row.Gtid); err != nil {
				return nil, herror.Wrap(err)
			}
			list = append(list, row)
		}
		if err := rows.Err(); err != nil {
			return nil, herror.Wrap(err)
		}
		return list, nil
	})
}
