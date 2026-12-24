package doris

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	gomysql "github.com/go-mysql-org/go-mysql/mysql"
	"github.com/go-sql-driver/mysql"
	"github.com/pingcap/tidb/pkg/parser"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hbuf"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/canal"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

// DorisResponse Doris 响应。
type DorisResponse struct {
	TxnId                  int    `json:"TxnId"`
	Label                  string `json:"Label"`
	Comment                string `json:"Comment"`
	TwoPhaseCommit         string `json:"TwoPhaseCommit"`
	Status                 string `json:"Status"`
	Message                string `json:"Message"`
	NumberTotalRows        int    `json:"NumberTotalRows"`
	NumberLoadedRows       int    `json:"NumberLoadedRows"`
	NumberFilteredRows     int    `json:"NumberFilteredRows"`
	NumberUnselectedRows   int    `json:"NumberUnselectedRows"`
	LoadBytes              int    `json:"LoadBytes"`
	LoadTimeMs             int    `json:"LoadTimeMs"`
	BeginTxnTimeMs         int    `json:"BeginTxnTimeMs"`
	StreamLoadPutTimeMs    int    `json:"StreamLoadPutTimeMs"`
	ReadDataTimeMs         int    `json:"ReadDataTimeMs"`
	WriteDataTimeMs        int    `json:"WriteDataTimeMs"`
	ReceiveDataTimeMs      int    `json:"ReceiveDataTimeMs"`
	CommitAndPublishTimeMs int    `json:"CommitAndPublishTimeMs"`
}

// RowData 单表待上传的行缓冲：CSV 首行为列头（列名 + __op），后续为数据行。
// strings.Builder 不可复制，map 中必须以指针持有。
type RowData struct {
	columns []string
	buffer  bytes.Buffer
}

func NewDoris(ctx context.Context) *Doris {
	return &Doris{
		ctx:              ctx,
		parser:           parser.New(),
		client:           &http.Client{Timeout: 60 * time.Second},
		scanInterval:     time.Second, // 日志目录扫描间隔默认值（SetConfig 按配置覆盖）。
		rows:             make(map[canal.InstanceId]map[canal.SchemaName]map[canal.TableName]*RowData),
		position:         make(map[canal.InstanceId]string),
		consumedPosition: make(map[canal.InstanceId]string),
		dumpDone:         make(map[canal.InstanceId]bool),
	}
}

type Doris struct {
	ctx              context.Context
	parser           *parser.Parser
	cfg              atomic.Pointer[Config]
	connLock         sync.Mutex
	db               atomic.Pointer[sql.DB]
	client           *http.Client
	scanInterval     time.Duration
	logDir           string
	monitor          atomic.Pointer[canal.Monitor] // 监控器：上传/DDL/积压埋点，nil 时不统计。
	rows             map[canal.InstanceId]map[canal.SchemaName]map[canal.TableName]*RowData
	position         map[canal.InstanceId]string
	consumedPosition map[canal.InstanceId]string
	dumpDone         map[canal.InstanceId]bool // 实例全量同步是否已完成（见 dumpCompleted）
	scanLock         sync.Mutex                // ScanFile 互斥：消费循环与启动时同步扫描不可并发
}

// SetMonitor 挂载监控器（上传与 DDL 埋点），nil 关闭统计。
// 原子指针存储：与消费和积压统计 goroutine 的读取无竞态，可在 SetConfig 之后调用。
func (d *Doris) SetMonitor(m *canal.Monitor) {
	d.monitor.Store(m)
}

// getMonitor 返回当前挂载的监控器（并发安全）。
func (d *Doris) getMonitor() *canal.Monitor {
	return d.monitor.Load()
}

// SetConfig 设置配置并启动 goroutine 执行上传逻辑。
func (d *Doris) SetConfig(ctx context.Context, cfg *Config) error {
	d.cfg.Store(cfg)
	var err error
	d.logDir, err = filepath.Abs(cfg.LogDir)
	if err != nil {
		return herror.Wrap(err)
	}
	// 扫描间隔零值回退默认 1s（与 canal 端默认 flush 间隔对齐）。
	if cfg.ScanInterval > 0 {
		d.scanInterval = cfg.ScanInterval
	}

	// interpolateParams 由 go-sql-driver 在客户端插值参数（不发 COM_STMT_PREPARE）：
	// Doris 关闭 server-side prepared statement（enable_server_side_prepared_statement
	// 默认 false）时，带参查询会报 1105 Failed to prepare statement，客户端插值直接绕过。
	db, err := sql.Open("mysql", fmt.Sprintf("%s:%s@tcp(%s)/%s?"+cfg.Params, cfg.Username, cfg.Password, cfg.Host, cfg.Schema))
	if err != nil {
		return herror.Wrap(err)
	}
	d.db.Store(db)

	if err := d.CreateLogRecord(ctx); err != nil {
		return err
	}

	go d.monitorBacklog(d.logDir, d.scanInterval)

	err = d.ScanFile(ctx)
	if err != nil {
		return err
	}

	go d.loop()
	return nil
}

// retry 否则跳过调用。fun 返回 driver.ErrBadConn 或包装该错误时等待 1 秒。
func (d *Doris) retry[T any](ctx context.Context, fun func(ctx context.Context) (T, error)) (ret T, err error) {
	cfg := d.cfg.Load()
	if cfg == nil {
		var t T
		return t, herror.NewError("not find database config")
	}
	// 首次尝试 + MaxBadConnRetries 次重试（仅 driver.ErrBadConn 重试）。
	for i := 0; i < cfg.MaxBadConnRetries+1; i++ {
		ret, err = fun(ctx)
		if err == nil {
			return
		} else if errors.Is(err, driver.ErrBadConn) {
			time.Sleep(time.Second * time.Duration(i+1))
			continue
		}
	}
	return
}

// GetReplicationNum 动态探测并计算最安全的副本数
func (d *Doris) GetReplicationNum(ctx context.Context) (int, error) {
	return d.retry(ctx, func(ctx context.Context) (int, error) {
		db := d.db.Load()
		if db == nil {
			return 0, herror.NewError("not find database config")
		}
		query, err := db.QueryContext(ctx, "SELECT COUNT(*) AS available_be_count FROM BACKENDS() WHERE `Alive` = true;")
		if err != nil {
			return 0, herror.Wrap(err)
		}
		defer query.Close()

		var count int
		if query.Next() {
			if err := query.Scan(&count); err != nil {
				return 0, herror.Wrap(err)
			}
		}
		if err := query.Err(); err != nil {
			return 0, herror.Wrap(err)
		}

		if count > 3 {
			return 3, nil
		}
		if count <= 0 {
			return 1, nil
		}
		return count, nil
	})
}

// StreamLoad 通过 StreamLoad 接口向 Doris 上传数据（业务表与 cdc_record 位点表
// 共用同一通道，这里统一埋上传指标，与 hcdc 一致）。instanceId 用于按源实例分层统计。
func (d *Doris) StreamLoad(ctx context.Context, instanceId canal.InstanceId, schema canal.SchemaName, table canal.TableName, columns []string, reader io.Reader) error {
	cfg := d.cfg.Load()
	if cfg == nil {
		return herror.NewError(`not find database config`)
	}
	parse, err := url.Parse(cfg.LoadURL)
	if err != nil {
		return err
	}
	parse.Path = fmt.Sprintf("/api/%s/%s/_stream_load", schema, table)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, parse.String(), reader)
	if err != nil {
		return herror.Wrap(err)
	}
	req.SetBasicAuth(cfg.Username, cfg.Password)
	req.Header.Set("Expect", "100-continue")
	req.Header.Set("column_separator", ",")
	if len(cfg.CloudCluster) > 0 {
		req.Header.Set("cloud_cluster", cfg.CloudCluster)
	}

	// ✨ 核心映射：动态把从文件首行解析出来的 columns 传给 Doris
	req.Header.Set("columns", strings.Join(columns, ","))
	req.Header.Set("merge_type", "MERGE")
	req.Header.Set("delete", "__op=2")
	//关闭严格类型转换检查。某些无法转换的值可以变为 NULL，但 NOT NULL 等约束仍然生效。
	req.Header.Set("strict_mode", "false")

	start := time.Now()
	resp, err := d.client.Do(req)
	if err != nil {
		d.recordUploadError(instanceId)
		return herror.Wrap(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		d.recordUploadError(instanceId)
		return herror.NewError("doris stream load failed: " + resp.Status)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		d.recordUploadError(instanceId)
		return herror.Wrap(err)
	}

	var dorisResp DorisResponse
	if err = json.Unmarshal(body, &dorisResp); err != nil {
		d.recordUploadError(instanceId)
		return herror.Wrap(err)
	}
	if dorisResp.Status != "Success" {
		d.recordUploadError(instanceId)
		return herror.NewError("doris stream load failed: " + instanceId.String() + " " + string(schema) + "." + string(table) + " " + string(body))
	}
	d.recordUpload(instanceId, 1, int64(dorisResp.LoadBytes), int64(dorisResp.NumberLoadedRows), time.Since(start).Milliseconds())
	return nil
}

// recordUpload 记录一次成功上传（文件数、字节数、行数与耗时）。
func (d *Doris) recordUpload(instanceId canal.InstanceId, files, bytes, rows, ms int64) {
	if m := d.getMonitor(); m != nil {
		m.Upload(instanceId, files, bytes, rows, ms)
	}
}

// recordUploadError 记录一次上传失败。
func (d *Doris) recordUploadError(instanceId canal.InstanceId) {
	if m := d.getMonitor(); m != nil {
		m.UploadError(instanceId)
	}
}

// recordDDL 记录一次 DDL 处理成功（按动作细分）。
func (d *Doris) recordDDL(instanceId canal.InstanceId, action ddl.Action) {
	if m := d.getMonitor(); m != nil {
		m.DDL(instanceId, action)
	}
}

// recordDDLError 记录一次 DDL 处理失败。
func (d *Doris) recordDDLError(instanceId canal.InstanceId) {
	if m := d.getMonitor(); m != nil {
		m.DDLError(instanceId)
	}
}

// recordScanError 记录一次日志文件解析失败。
func (d *Doris) recordScanError(instanceId canal.InstanceId) {
	if m := d.getMonitor(); m != nil {
		m.ScanError(instanceId)
	}
}

func (d *Doris) loop() {
	ticker := time.NewTicker(d.scanInterval)
	defer ticker.Stop()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-ticker.C:
			ctx := hlog.WithContext(d.ctx, "")
			err := d.ScanFile(ctx)
			if err != nil {
				herror.PrintStack(ctx, err)
			}
		}
	}
}

// monitorBacklog 独立于消费循环采样，避免整批上传完成前积压指标停留在旧值。
func (d *Doris) monitorBacklog(logDir string, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for d.ctx.Err() == nil {
		if err := d.refreshBacklog(logDir); err != nil {
			hlog.Warn(d.ctx, "Failed to refresh log backlog: %v", err)
		}
		select {
		case <-d.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// minLogFileUnixNano 日志文件名时间戳下限（2000-01-01T00:00:00Z 的 UnixNano）。
// 文件名 {unixnano}_{instanceId} 的时间戳部分必须不小于该值：任何 2000 年后的
// 正常日志都满足；旧格式 {instanceId}_{unixnano} 的首段是实例 ID（数值远小于
// 纳秒量级），会被拒绝，避免被错误归属解析。
const minLogFileUnixNano int64 = 946684800000000000

// parseLogFileName 解析日志文件名，返回源实例 ID 与落盘时间戳（UnixNano）。
// 命名格式为 {unixnano}_{instanceId}.log：时间戳在前，消费端字典序扫描时同一
// 时间段内不同源实例的日志交错消费，避免单个实例日志量大时饿死其他实例。
func parseLogFileName(name string) (canal.InstanceId, int64, error) {
	base := strings.TrimSuffix(name, filepath.Ext(name))
	parts := strings.SplitN(base, "_", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid log file name %q", name)
	}
	nano, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || nano < minLogFileUnixNano {
		return 0, 0, fmt.Errorf("invalid log file name %q", name)
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid log file name %q", name)
	}
	return canal.InstanceId(id), nano, nil
}

// refreshBacklog 统计日志目录中按实例聚合的待处理文件积压（文件数/字节数与最老
// 文件落盘时间戳），供监控端计算采集到消费的滞后。每次扫描清零没有待处理文件的实例。
func (d *Doris) refreshBacklog(logDir string) error {
	m := d.getMonitor()
	if m == nil {
		return nil
	}
	entries, err := os.ReadDir(logDir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	type backlogStat struct {
		files, bytes int64
		oldestNano   int64
	}
	stats := make(map[canal.InstanceId]*backlogStat)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		instanceId, nano, err := parseLogFileName(entry.Name())
		if err != nil {
			continue
		}
		info, err := os.Stat(filepath.Join(logDir, entry.Name()))
		if os.IsNotExist(err) {
			// 消费循环可能已删除目录列表中的文件。
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		st := stats[instanceId]
		if st == nil {
			st = &backlogStat{}
			stats[instanceId] = st
		}
		st.files++
		st.bytes += info.Size()
		if nano > 0 && (st.oldestNano == 0 || nano < st.oldestNano) {
			st.oldestNano = nano
		}
	}
	for _, id := range m.InstanceIds() {
		if _, pending := stats[id]; !pending {
			m.Backlog(id, 0, 0, 0)
		}
	}
	for id, st := range stats {
		m.Backlog(id, st.files, st.bytes, st.oldestNano)
	}
	return nil
}

// ScanFile 扫描 logDir 下的 .log 文件并按文件名字典序消费：
// 解析 hbuf 序列化的 LogFile 后逐行分发；仅当文件内所有日志行都被成功消费后才删除
// 文件，失败或含未支持动作的文件保留至下轮重试。
func (d *Doris) ScanFile(withContext context.Context) error {
	d.scanLock.Lock()
	defer d.scanLock.Unlock()
	if d.logDir == "" {
		return nil
	}
	files, err := filepath.Glob(filepath.Join(d.logDir, "*.log"))
	if err != nil {
		return herror.Wrap(err)
	}
	sort.Strings(files)

	for _, path := range files {
		name := filepath.Base(path)
		// 文件名携带写入方实例 ID 与落盘时间戳，用于位点/快照归属与积压统计。
		instanceId, _, err := parseLogFileName(name)
		if err != nil {
			hlog.Error(withContext, "scan file %s: parse instance id: %v", name, err)
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return herror.Wrap(err)
		}
		logFile := &ddl.File{}
		if err := hbuf.Unmarshal(data, logFile); err != nil {
			hlog.Error(withContext, "scan file %s: unmarshal: %v", name, err)
			d.recordScanError(canal.InstanceId(instanceId))
			continue
		}
		// 已消费位点检测（三态）：
		// 1. 结束位点（末行 PosSynced 的 GTID）严格早于已消费位点：整个文件已消费
		//    （canal 从旧位点重放的过期文件），直接清理。位点相同的文件不跳过——
		//    dump 全量同步的多个文件共享同一快照位点（建表文件 + 逐批数据文件），
		//    跳过会丢数据；相等位点重放依赖幂等兜底。
		// 2. 起始位点（文件头 StartGtid）被覆盖但结束位点未覆盖：文件横跨已消费区间
		//    （canal 从旧位点重放），未覆盖事务仍需消费，重复事务依赖幂等重放。
		// 3. 含 DumpDone 标记的文件永不按位点跳过：断点续传轮标记文件位点取最旧
		//    快照位点（MinGTID），早于本轮 dump 数据文件的快照位点，位点判断会将其
		//    误判为过期文件直接删除，丢失完成标记后位点永不持久化、重启反复全量。
		consumedPos := d.consumedPositionOf(withContext, canal.InstanceId(instanceId))
		// 全量完成状态惰性初始化（每实例一次）：启动时位点表已有持久化位点说明历史
		// 上完成过 dump；否则处于首轮 dump 阶段，只有消费到 DumpDone 标记才置完成，
		// 期间消费的文件不持久化位点（见 flushRows）。
		if _, ok := d.dumpDone[canal.InstanceId(instanceId)]; !ok {
			d.dumpDone[canal.InstanceId(instanceId)] = consumedPos != ""
			if consumedPos != "" {
				// 位点存在即视为全量已完成：若该位点是旧版本 bug 遗留的 dump 中间
				// 位点，需人工清位点表后重启重新全量。
				hlog.Warn(withContext, "instance %d: persisted position %s exists, dump treated as completed; "+
					"clear %s.log_position if full sync is actually incomplete", instanceId, consumedPos, d.quotedRecordSchema())
			}
		}

		if !hasDumpDone(logFile) {
			if pos := lastPosSynced(logFile); pos != "" && gtidContains(consumedPos, pos) && !gtidContains(pos, consumedPos) {
				if err := os.Remove(path); err != nil {
					return herror.Wrap(err)
				}
				hlog.Info(withContext, "scan file %s already consumed, removed", name)
				continue
			}
		}
		if logFile.StartGtid != "" && gtidContains(consumedPos, logFile.StartGtid) {
			hlog.Info(withContext, "scan file %s overlaps consumed position, replay idempotently", name)
		}
		// 逐行分发；遇到未消费的行即保留文件，避免丢失未支持动作的日志。
		consumed := true
		filePos := lastPosSynced(logFile)
		for i := range logFile.Rows {
			handled, err := d.onLogRow(withContext, instanceId, &logFile.Rows[i], filePos)
			if err != nil {
				return herror.Wrap(err)
			}
			if !handled {
				consumed = false
				break
			}
		}
		if !consumed {
			continue
		}
		// 文件是事务边界（canal 端在事务边界切隔），缓冲的行随文件一起上传，成功后删除。
		if err := d.flushRows(withContext, instanceId); err != nil {
			return herror.Wrap(err)
		}
		if err := os.Remove(path); err != nil {
			return herror.Wrap(err)
		}
		// 消费成功后推进已消费位点（文件内最后一行 PosSynced 的 GTID）。
		d.consumedPosition[instanceId] = d.position[instanceId]
		hlog.Info(withContext, "scan file %s consumed and removed", name)
	}
	return nil
}

// onLogRow 消费单条日志行，返回是否已处理。未支持的动作返回 (false, nil)，
// ScanFile 将保留其所在文件等待后续版本消费。filePos 为文件末行 PosSynced 的
// GTID（文件位点），DDL 行的表结构快照用它作为生效位点。
func (d *Doris) onLogRow(ctx context.Context, instanceId canal.InstanceId, row *ddl.Row, filePos string) (bool, error) {
	switch row.Action {
	case ddl.ActionPosSynced:
		if row.PosSynced == nil {
			return true, nil
		}
		d.position[instanceId] = row.PosSynced.Pos
		return true, nil
	case ddl.ActionDumpDone:
		// 全量同步完成标记：此后快照位点才允许持久化，重启后才可跳过全量。
		d.dumpDone[instanceId] = true
		hlog.Info(ctx, "consume DumpDone marker, instance %d", instanceId)
		return true, nil
	case ddl.ActionInsert:
		if row.Insert == nil {
			return true, nil
		}
		data := d.rowData(instanceId, row.SchemaName, row.Insert.TableName, row.Insert.Columns)
		for _, values := range row.Insert.Rows {
			data.append(values.Rows, 0)
		}
		return true, nil
	case ddl.ActionUpdate:
		if row.Update == nil {
			return true, nil
		}
		data := d.rowData(instanceId, row.SchemaName, row.Update.TableName, row.Update.Columns)
		for _, values := range row.Update.Rows {
			data.append(values.OldRows, 2)
			data.append(values.NewRows, 1)
		}
		return true, nil
	case ddl.ActionDelete:
		if row.Delete == nil {
			return true, nil
		}
		data := d.rowData(instanceId, row.SchemaName, row.Delete.TableName, row.Delete.Columns)
		for _, values := range row.Delete.Rows {
			data.append(values.Rows, 2)
		}
		return true, nil
	case ddl.ActionCreateSchema:
		err := d.flushRows(ctx, instanceId)
		if err != nil {
			return false, err
		}
		return d.retry(ctx, func(ctx context.Context) (bool, error) {
			if err := d.exec(ctx, "CREATE DATABASE IF NOT EXISTS `"+d.targetSchema(row.SchemaName)+"`"); err != nil {
				d.recordDDLError(instanceId)
				return true, err
			}
			d.recordDDL(instanceId, row.Action)
			return true, nil
		})
	case ddl.ActionDropSchema:
		err := d.flushRows(ctx, instanceId)
		if err != nil {
			return false, err
		}
		return d.retry(ctx, func(ctx context.Context) (bool, error) {
			if err := d.exec(ctx, "DROP DATABASE IF EXISTS `"+d.targetSchema(row.SchemaName)+"`"); err != nil {
				d.recordDDLError(instanceId)
				return true, err
			}
			d.recordDDL(instanceId, row.Action)
			return true, nil
		})
	case ddl.ActionCreateTable:
		err := d.flushRows(ctx, instanceId)
		if err != nil {
			return false, err
		}
		if row.CreateTable == nil {
			return true, nil
		}
		// 运行时 DDL（上游新建库）不会触发初始化建库路径，建表前先确保目标库存在（与 hcdc 一致）。
		if err := d.exec(ctx, "CREATE DATABASE IF NOT EXISTS `"+d.targetSchema(row.SchemaName)+"`"); err != nil {
			d.recordDDLError(instanceId)
			return false, err
		}
		num, err := d.GetReplicationNum(ctx)
		if err != nil {
			return false, err
		}
		if num > 3 {
			num = 3
		}
		return d.retry(ctx, func(ctx context.Context) (bool, error) {
			if err := d.exec(ctx, logCreateTableToSQL(d.targetSchema(row.SchemaName), row.CreateTable, num)); err != nil {
				d.recordDDLError(instanceId)
				return true, err
			}
			d.recordDDL(instanceId, row.Action)

			pos := filePos
			if pos == "" {
				pos = d.position[instanceId]
			}
			return true, d.SaveLogTable(ctx, instanceId, canal.SchemaName(row.SchemaName), canal.TableName(row.CreateTable.Name), pos, row.CreateTable.CreateSql)
		})
	case ddl.ActionAlterTable:
		err := d.flushRows(ctx, instanceId)
		if err != nil {
			return false, err
		}
		if row.AlterTable == nil {
			return true, nil
		}
		sql := logAlterTableToSQL(row.AlterTable)
		if sql == "" {
			// Doris 不支持的动作（DROP PRIMARY KEY/索引重命名/可见性/分区类）直接跳过。
			return true, nil
		}
		return d.retry(ctx, func(ctx context.Context) (bool, error) {
			// 从旧位点恢复时，位点之前已执行的 DDL 会被重放，重复执行 ALTER 会报
			// 列已存在/已删除错误。日志携带 ALTER 后的完整建表 SQL，先与目标表现有
			// 列集合比对：一致说明已应用（幂等跳过），仅刷新快照不重复执行。
			applied := row.AlterTable.CreateSql != "" && d.alterApplied(ctx, row.SchemaName, row.AlterTable.TableName, row.AlterTable.CreateSql)
			if !applied {
				if err := d.exec(ctx, "ALTER TABLE `"+d.targetSchema(row.SchemaName)+"`.`"+row.AlterTable.TableName+"` "+sql); err != nil &&
					!errors.Is(err, &mysql.MySQLError{Number: 1105}) {
					d.recordDDLError(instanceId)
					return true, err
				}
			}
			d.recordDDL(instanceId, row.Action)
			// 协议携带 ALTER 后的完整建表 SQL 时更新表结构快照（重启后按位点恢复）。
			if row.AlterTable.CreateSql != "" {
				pos := filePos
				if pos == "" {
					pos = d.position[instanceId]
				}
				return true, d.SaveLogTable(ctx, instanceId, canal.SchemaName(row.SchemaName), canal.TableName(row.AlterTable.TableName), pos, row.AlterTable.CreateSql)
			}
			return true, nil
		})
	case ddl.ActionDropTable:
		err := d.flushRows(ctx, instanceId)
		if err != nil {
			return false, err
		}
		if row.DropTable == nil {
			return true, nil
		}
		return d.retry(ctx, func(ctx context.Context) (bool, error) {
			if err := d.exec(ctx, "DROP TABLE IF EXISTS `"+d.targetSchema(row.SchemaName)+"`.`"+row.DropTable.TableName+"`"); err != nil {
				d.recordDDLError(instanceId)
				return true, err
			}
			d.recordDDL(instanceId, row.Action)
			return true, nil
		})
	case ddl.ActionRenameTable:
		err := d.flushRows(ctx, instanceId)
		if err != nil {
			return false, err
		}
		if row.RenameTable == nil {
			return true, nil
		}
		return d.retry(ctx, func(ctx context.Context) (bool, error) {
			if err := d.exec(ctx, "ALTER TABLE `"+d.targetSchema(row.SchemaName)+"`.`"+row.RenameTable.OldTableName+"` RENAME `"+row.RenameTable.NewTableName+"`"); err != nil {
				d.recordDDLError(instanceId)
				return true, err
			}
			d.recordDDL(instanceId, row.Action)
			return true, nil
		})
	case ddl.ActionTruncate:
		err := d.flushRows(ctx, instanceId)
		if err != nil {
			return false, err
		}
		if row.Truncate == nil {
			return true, nil
		}
		return d.retry(ctx, func(ctx context.Context) (bool, error) {
			if err := d.exec(ctx, "TRUNCATE TABLE `"+d.targetSchema(row.SchemaName)+"`.`"+row.Truncate.TableName+"`"); err != nil {
				d.recordDDLError(instanceId)
				return true, err
			}
			d.recordDDL(instanceId, row.Action)
			return true, nil
		})
	default:
		return false, nil
	}
}

// rowData 返回指定表待上传的行缓冲；首次访问时写入 CSV 列头（列名 + __op）。
func (d *Doris) rowData(instanceId canal.InstanceId, schema string, table string, columns []string) *RowData {
	schemas, ok := d.rows[instanceId]
	if !ok {
		schemas = make(map[canal.SchemaName]map[canal.TableName]*RowData)
		d.rows[instanceId] = schemas
	}
	tables, ok := schemas[canal.SchemaName(schema)]
	if !ok {
		tables = make(map[canal.TableName]*RowData)
		schemas[canal.SchemaName(schema)] = tables
	}
	data, ok := tables[canal.TableName(table)]
	if !ok {
		data = &RowData{}
		data.columns = columns
		tables[canal.TableName(table)] = data
	}
	return data
}

// append 追加一行数据。op：0 插入、1 更新、2 删除，与 StreamLoad 的 delete 头（__op=2）语义对应。
func (t *RowData) append(values []string, op int) {
	for i, val := range values {
		if i > 0 {
			t.buffer.WriteString(",")
		}
		t.buffer.WriteString(val)
	}
	t.buffer.WriteString(",")
	t.buffer.WriteString(strconv.Itoa(op))
	t.buffer.WriteString("\n")
}

// flushRows 把实例缓冲的行数据上传到 Doris：首行 CSV 列头剥离后作为 columns 参数，
// 其余数据行作为 StreamLoad 的 body（与 hcdc 的 ReadFile 剥离首行一致）。
// 无论成败都清空缓冲：失败时数据仍保留在日志文件中，下轮重新缓冲重试，避免重复追加。
func (d *Doris) flushRows(ctx context.Context, instanceId canal.InstanceId) error {
	if schemas, ok := d.rows[instanceId]; ok {
		defer delete(d.rows, instanceId)
		for schema, tables := range schemas {
			for table, data := range tables {
				if len(data.columns) == 0 {
					continue
				}
				if err := d.StreamLoad(ctx, instanceId, canal.SchemaName(d.targetSchema(string(schema))), table, data.columns, &data.buffer); err != nil {
					return err
				}
			}
		}
	}
	// 位点保存与数据缓冲解耦：DumpDone 标记文件只有标记行、无 DML 缓冲，若因
	// 缓冲为空提前返回，dump 完成后位点表始终为空，重启后反复重新全量。
	// 位点为空时不保存：无位点的文件消费不推进位点，也不覆盖已有位点。
	if pos := d.position[instanceId]; pos != "" {
		// 全量未完成前不持久化位点：dump 分批写入多个文件，若中途退出，未持久化的
		// 位点保证重启后重新全量（位点空→canal 重新 dump），避免跳过 dump 造成
		// 历史数据缺失。只有消费到 DumpDone 标记（或启动时已有位点）才允许保存。
		if d.dumpDone[instanceId] {
			hlog.Info(ctx, "save log position %s for instance %d", pos, instanceId)
			if err := d.SaveLogPosition(ctx, instanceId, pos); err != nil {
				return err
			}
		}
	}
	return nil
}

// hasDumpDone 判断日志文件是否含全量同步完成标记行。含标记的文件携带状态转换
// （消费后才允许持久化位点），位点再旧也必须逐行消费，不得按位点跳过。
func hasDumpDone(logFile *ddl.File) bool {
	for i := range logFile.Rows {
		if logFile.Rows[i].Action == ddl.ActionDumpDone {
			return true
		}
	}
	return false
}

// lastPosSynced 返回日志文件中最后一行位点同步行的 GTID，无则返回空。
func lastPosSynced(logFile *ddl.File) string {
	for i := len(logFile.Rows) - 1; i >= 0; i-- {
		row := &logFile.Rows[i]
		if row.Action == ddl.ActionPosSynced && row.PosSynced != nil {
			return row.PosSynced.Pos
		}
	}
	return ""
}

// parseGTIDSet 解析 MySQL 或 MariaDB 格式的 GTID 集合，无法解析返回 nil。
func parseGTIDSet(s string) gomysql.GTIDSet {
	if set, err := gomysql.ParseMysqlGTIDSet(s); err == nil {
		return set
	}
	if set, err := gomysql.ParseMariadbGTIDSet(s); err == nil {
		return set
	}
	return nil
}

// gtidContains 判断位点 pos 是否已被已消费位点 consumed 覆盖（即 pos <= consumed）。
// GTID 字符串无法直接比较大小（如 "1-10" < "1-9" 字典序），必须解析为 GTID 集合
// 用包含关系判断；兼容 MySQL 与 MariaDB 两种格式（MariaDB 格式无 uuid 前缀，
// ParseMysqlGTIDSet 失败后回退 ParseMariadbGTIDSet）。解析失败按未消费处理
// （返回 false，文件重新消费，DML/DDL 均幂等兜底）。
func gtidContains(consumed, pos string) bool {
	consumedSet := parseGTIDSet(consumed)
	posSet := parseGTIDSet(pos)
	return consumedSet != nil && posSet != nil && consumedSet.Contain(posSet)
}

// consumedPositionOf 返回实例已消费的位点：优先内存缓存，未缓存时从 Doris 位点表
// 加载（重启恢复场景）。读取失败按未消费处理（返回空，文件重新消费，DML/DDL 均幂等）。
func (d *Doris) consumedPositionOf(ctx context.Context, instanceId canal.InstanceId) string {
	if pos, ok := d.consumedPosition[instanceId]; ok {
		return pos
	}
	pos, err := d.ReadLogPosition(ctx, instanceId)
	if err != nil {
		hlog.Error(ctx, "read consumed position for instance %d: %v", instanceId, err)
		return ""
	}
	d.consumedPosition[instanceId] = pos
	return pos
}

// targetSchema 把源库名映射为 Doris 目标库名（拼接 SchemaPrefix 前缀，与 hcdc 一致）。
func (d *Doris) targetSchema(src string) string {
	cfg := d.cfg.Load()
	if cfg == nil || cfg.SchemaPrefix == "" {
		return src
	}
	return cfg.SchemaPrefix + src
}

func (d *Doris) recordSchema() canal.SchemaName {
	return canal.SchemaName(d.targetSchema("cdc_record"))
}

func (d *Doris) quotedRecordSchema() string {
	return canal.QuoteIdentifier(string(d.recordSchema()))
}

// exec 执行单条 DDL SQL。
func (d *Doris) exec(ctx context.Context, query string) error {
	db := d.db.Load()
	if db == nil {
		return herror.NewError("not find database config")
	}
	hlog.Info(ctx, "doris exec: %s", query)
	if _, err := db.ExecContext(ctx, query); err != nil {
		return herror.Wrap(err)
	}
	return nil
}
