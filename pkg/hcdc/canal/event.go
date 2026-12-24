package canal

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-mysql-org/go-mysql/mysql"
	"github.com/go-mysql-org/go-mysql/replication"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hbuf"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

func NewLogEvent(logDir string, duration time.Duration, batchSize uint32, instanceId InstanceId) *LogEvent {
	// 启动时清理上次异常退出残留的 .temp（写入未完成未改名的文件）。
	cleanTempFiles(logDir, instanceId)

	return &LogEvent{
		logFile:    &ddl.File{Rows: make([]ddl.Row, 0)},
		LogDir:     logDir,
		duration:   max(duration, time.Second),
		batchSize:  max(batchSize, 10000),
		instanceId: instanceId,
		fileStart:  time.Now(),
	}
}

type LogEvent struct {
	logFile       *ddl.File
	LogDir        string
	duration      time.Duration //切隔文件时间间隔
	batchSize     uint32        //大于maxLine行数则切隔文件
	instanceId    InstanceId    // 实例ID
	monitor       *Monitor      // 监控器：采集行数/字节/错误埋点，nil 时不统计。
	fileStart     time.Time     // 当前文件首行写入时间，duration 切隔基准。
	fileStartGtid string        // 文件覆盖的位点区间（起始位点 ~ 末行 PosSynced 位点）。
	inTxn         bool          // 是否处于事务中，事务中的行不切隔。
	rotate        bool          // 行数已达标，待事务边界切隔。
	lock          sync.Mutex    // 缓冲与切隔状态互斥：ticker flush 与 binlog 追加并发访问。
}

// SetMonitor 挂载监控器（采集端埋点），nil 关闭统计。
func (h *LogEvent) SetMonitor(m *Monitor) {
	h.monitor = m
}

func (h *LogEvent) OnRotate(header *replication.EventHeader, rotateEvent *replication.RotateEvent) error {
	return nil
}

func (h *LogEvent) OnTableChanged(header *replication.EventHeader, schema string, table string) error {
	return nil
}

func (h *LogEvent) OnXID(header *replication.EventHeader, nextPos mysql.Position) error {
	h.lock.Lock()
	h.inTxn = false
	h.lock.Unlock()
	return nil
}

func (h *LogEvent) OnGTID(header *replication.EventHeader, gtidEvent mysql.BinlogGTIDEvent) error {
	next, err := gtidEvent.GTIDNext()
	if err != nil {
		return err
	}
	// 记录文件起始事务位点：多事务文件里第一个事务的 GTID，flush 时写入文件头。
	h.lock.Lock()
	if h.fileStartGtid == "" {
		h.fileStartGtid = next.String()
	}
	h.inTxn = true
	h.lock.Unlock()
	return nil
}

func (h *LogEvent) OnPosSynced(header *replication.EventHeader, pos mysql.Position, set mysql.GTIDSet, force bool) error {
	gtid := ""
	if set != nil {
		gtid = set.String()
	}
	h.lock.Lock()
	h.logFile.Rows = append(h.logFile.Rows, ddl.Row{
		Action: ddl.ActionPosSynced,
		PosSynced: &ddl.PosSynced{
			Pos: gtid,
		},
	})
	// PosSynced 行也计入文件行数。
	h.markRotate()
	// DDL（QueryEvent）隐式提交且 binlog 中无 XID 结束事件，force 调用（DDL/rotate）
	// 越过 inTxn 检查直接落盘；事务中的 DML 仍等待 XID 边界切隔，保证不跨文件拆分。
	needFlush := force || h.rotate || (h.duration > 0 && time.Since(h.fileStart) >= h.duration)
	if h.inTxn && !force {
		needFlush = false
	}
	h.lock.Unlock()
	if needFlush {
		return h.flush()
	}
	return nil
}

func (h *LogEvent) OnRowsQueryEvent(e *replication.RowsQueryEvent) error {
	hlog.Debug(hlog.NewContext(), "OnRowsQueryEvent %s", string(e.Query))
	return nil
}

func (h *LogEvent) OnTableNotFound(header *replication.EventHeader, event *replication.RowsEvent) error {
	hlog.Debug(hlog.NewContext(), "OnTableNotFound %s %s", event.Table.Schema, event.Table.Table)
	return nil
}

func (h *LogEvent) String() string {
	return "BinLog"
}

func (h *LogEvent) OnRow(event *RowsEvent) error {
	row := ddl.Row{
		SchemaName: event.Schema,
	}
	switch event.Action {
	case InsertAction:
		insert := &ddl.Insert{
			TableName: event.Table.Name,
			Columns:   columnsToStrings(event.Table),
			Rows:      make([]ddl.Rows, 0, len(event.Rows)),
		}
		var rows, bytes int64
		for _, values := range event.Rows {
			text := rowToStrings(event.Table, values)
			insert.Rows = append(insert.Rows, ddl.Rows{Rows: text})
			rows++
			bytes += stringsBytes(text)
		}
		h.capture(rows, bytes)
		row.Action = ddl.ActionInsert
		row.Insert = insert
	case UpdateAction:
		update := &ddl.Update{
			TableName: event.Table.Name,
			Columns:   columnsToStrings(event.Table),
			Rows:      make([]ddl.UpdateRows, 0, len(event.Rows)/2),
		}
		var rows, bytes int64
		for i := 0; i+1 < len(event.Rows); i += 2 {
			oldStrs := rowToStrings(event.Table, event.Rows[i])
			newStrs := rowToStrings(event.Table, event.Rows[i+1])
			update.Rows = append(update.Rows, ddl.UpdateRows{
				OldRows: oldStrs,
				NewRows: newStrs,
			})
			rows += 2
			bytes += stringsBytes(oldStrs) + stringsBytes(newStrs)
		}
		h.capture(rows, bytes)
		row.Action = ddl.ActionUpdate
		row.Update = update
	case DeleteAction:
		del := &ddl.Delete{
			TableName: event.Table.Name,
			Columns:   columnsToStrings(event.Table),
			Rows:      make([]ddl.Rows, 0, len(event.Rows)),
		}
		var rows, bytes int64
		for _, values := range event.Rows {
			strs := rowToStrings(event.Table, values)
			del.Rows = append(del.Rows, ddl.Rows{Rows: strs})
			rows++
			bytes += stringsBytes(strs)
		}
		h.capture(rows, bytes)
		row.Action = ddl.ActionDelete
		row.Delete = del
	default:
		return nil
	}
	// 追加与 flush 互斥：flush 完成后缓冲被重置为新实例，先持锁追加保证不落入旧缓冲。
	h.lock.Lock()
	h.logFile.Rows = append(h.logFile.Rows, row)
	h.markRotate()
	h.lock.Unlock()
	return nil
}

// AppendInsert 追加全量同步的 Insert 日志行（dump 使用）：values 已是 CSV 字符串，
// types 为每列的值类型分类（与 binlog 路径的 rowTypes 对齐），
// 与 binlog 路径共用 logFile 缓冲与切隔 flush 逻辑，消费端无需区分数据来源。
func (h *LogEvent) AppendInsert(schema, table string, columns []string, rows [][]string) {
	insert := &ddl.Insert{
		TableName: table,
		Columns:   columns,
		Rows:      make([]ddl.Rows, 0, len(rows)),
	}
	var bytes int64
	for _, values := range rows {
		insert.Rows = append(insert.Rows, ddl.Rows{Rows: values})
		bytes += stringsBytes(values)
	}
	h.capture(int64(len(rows)), bytes)
	h.lock.Lock()
	h.logFile.Rows = append(h.logFile.Rows, ddl.Row{
		Action:     ddl.ActionInsert,
		SchemaName: schema,
		Insert:     insert,
	})
	h.markRotate()
	h.lock.Unlock()
}

// capture 记录采集指标（行数与转换后字节数）。
func (h *LogEvent) capture(rows, bytes int64) {
	if h.monitor != nil {
		h.monitor.Capture(h.instanceId, rows, bytes)
	}
}

// stringsBytes 累加字符串列表的总长度（采集字节数按转换后 CSV 值计）。
func stringsBytes(strs []string) int64 {
	var n int64
	for _, s := range strs {
		n += int64(len(s))
	}
	return n
}

// AppendCreateTable 追加建表日志行（dump 使用）：消费端据此建目标表并保存表结构快照。
func (h *LogEvent) AppendCreateTable(schema string, create *ddl.Table) {
	h.lock.Lock()
	h.logFile.Rows = append(h.logFile.Rows, ddl.Row{
		Action:      ddl.ActionCreateTable,
		SchemaName:  schema,
		CreateTable: create,
	})
	h.markRotate()
	h.lock.Unlock()
}

// AppendDumpDone 追加全量同步完成标记行（dump 使用）：消费端仅在消费到该标记后才
// 允许持久化快照位点。没有该标记时 dump 中途退出重启会重新全量（不依赖位点跳过），
// 避免首次同步未完成就保存位点导致的历史数据缺失。
func (h *LogEvent) AppendDumpDone() {
	h.lock.Lock()
	h.logFile.Rows = append(h.logFile.Rows, ddl.Row{Action: ddl.ActionDumpDone})
	h.markRotate()
	h.lock.Unlock()
}

// Sync 写入位点行并按需切隔（复用 OnPosSynced）：dump 以快照位点作为文件位点，
// 同时作为文件头 StartGtid（与 binlog 路径的 OnGTID 对齐）。
func (h *LogEvent) Sync(gtid mysql.GTIDSet, force bool) error {
	h.lock.Lock()
	if h.fileStartGtid == "" && gtid != nil {
		h.fileStartGtid = gtid.String()
	}
	h.lock.Unlock()
	return h.OnPosSynced(nil, mysql.Position{}, gtid, force)
}

// markRotate 行数达到 maxLine 时标记待切隔：真正落盘在事务边界（OnPosSynced），
// 事务中的行先积累在内存，保证不跨文件拆分。
func (h *LogEvent) markRotate() {
	if h.batchSize > 0 && uint32(len(h.logFile.Rows)) >= h.batchSize {
		h.rotate = true
	}
}

// cleanTempFiles 清理该实例上次退出时未改名的日志文件。
func cleanTempFiles(logDir string, instanceId InstanceId) {
	if logDir == "" {
		return
	}
	entries, err := os.ReadDir(logDir)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		hlog.Error(hlog.NewContext(), "clean temp files: %v", err)
		return
	}
	suffix := "_" + strconv.FormatInt(int64(instanceId), 10) + ".temp"
	// 进度文件的崩溃残留 temp（dump_{id}.progress.temp），与日志 temp 一并清理。
	progressTemp := "dump_" + strconv.FormatInt(int64(instanceId), 10) + ".progress.temp"
	for _, entry := range entries {
		name := entry.Name()
		if name == progressTemp {
			if entry.Type().IsRegular() {
				_ = os.Remove(filepath.Join(logDir, name))
			}
			continue
		}
		timestamp, ok := strings.CutSuffix(name, suffix)
		if !ok || !entry.Type().IsRegular() {
			continue
		}
		if _, err := strconv.ParseInt(timestamp, 10, 64); err != nil {
			continue
		}
		path := filepath.Join(logDir, name)
		if err := os.Remove(path); err != nil {
			hlog.Error(hlog.NewContext(), "clean temp file %s: %v", path, err)
			continue
		}
		hlog.Info(hlog.NewContext(), "cleaned stale temp file %s", name)
	}
}

// flush 把当前 logFile 序列化写入 LogDir 并重置。仅在事务边界调用。
// LogDir 为空时保持纯内存模式，不落盘。与日志追加互斥：持锁期间缓冲不会被
// append 修改，重置后新追加的行进入新缓冲，避免丢行。
func (h *LogEvent) flush() error {
	h.lock.Lock()
	defer h.lock.Unlock()
	if h.LogDir == "" || len(h.logFile.Rows) == 0 {
		return nil
	}
	// 文件头写入起始事务位点（Marshal 前赋值）：多事务文件里首个事务的 GTID，
	// 消费端结合末行 PosSynced 位点得到文件覆盖的位点区间。
	h.logFile.StartGtid = h.fileStartGtid
	data, err := hbuf.Marshal(h.logFile)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(h.LogDir, 0755); err != nil {
		return err
	}
	// 文件名以落盘时间戳为前缀（{unixnano}_{instanceId}）：消费端按字典序扫描时，
	// 同一时间段内不同源实例的日志交错消费，避免单个实例日志量大时饿死其他实例。
	// 先写 .temp，消费端只识别 .log，不会读到写入一半的文件，写入完成后原子改名。
	nano := time.Now().UnixNano()
	name := strconv.FormatInt(nano, 10) + "_" + strconv.FormatInt(int64(h.instanceId), 10)
	tempPath := filepath.Join(h.LogDir, name+".temp")
	if err := os.WriteFile(tempPath, data, 0644); err != nil {
		return err
	}
	// 日志一旦改名就可能被 Doris 删除，登记和扣减按实例互斥。
	var im *instanceMetrics
	if h.monitor != nil {
		im = h.monitor.ensure(h.instanceId)
		im.fileMu.Lock()
		defer im.fileMu.Unlock()
	}
	if err := os.Rename(tempPath, filepath.Join(h.LogDir, name+".log")); err != nil {
		return err
	}
	if im != nil {
		h.monitor.addLogFile(im, nano, int64(len(data)))
	}
	h.logFile = &ddl.File{Rows: make([]ddl.Row, 0)}
	h.fileStartGtid = ""
	h.fileStart = time.Now()
	h.rotate = false
	return nil
}

func (h *LogEvent) OnDDL(ev *replication.EventHeader, pos mysql.Position, e *replication.QueryEvent, d *ddl.Row) error {
	h.lock.Lock()
	h.logFile.Rows = append(h.logFile.Rows, *d)
	h.markRotate()
	h.lock.Unlock()
	return nil
}

func (h *LogEvent) Run() {
	go func() {
		ticker := time.NewTicker(h.duration)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				err := h.flush()
				if err != nil {
					hlog.Error(hlog.NewContext(), "flush log file: %v", err)
				}
			}
		}
	}()
}
