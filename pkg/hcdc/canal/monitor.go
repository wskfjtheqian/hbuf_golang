package canal

import (
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/ddl"
)

// Monitor 是 pkg/cdc 同步链路的内置监控器（参考 hcdc monitor.go）。
// 采用「原子计数器 + 读写锁」实现，零第三方依赖，多 goroutine 并发安全。
// 与 hcdc 单实例监控不同，pkg/cdc 支持多源实例：指标按 instanceId 分层统计，
// 每个源实例可独立查询快照；第一个登记的实例为默认监控对象（Snapshot）。
type Monitor struct {
	// 启动时间与实例分层（实例指标惰性创建，map 只增不删）。
	startedAt    time.Time
	mu           sync.RWMutex
	instances    map[InstanceId]*instanceMetrics
	pendingFiles atomic.Int64 // 所有实例的待消费日志文件总数。

	// 第一个登记的源实例：Snapshot 的默认对象。
	firstSet atomic.Bool
	firstId  atomic.Int64
}

// instanceMetrics 单个源实例的监控指标。
type instanceMetrics struct {
	// 采集端（MySQL -> 日志，即 LogEvent.OnRow/AppendInsert）
	CaptureRows   atomic.Int64 // 累计采集行数
	CaptureBytes  atomic.Int64 // 累计采集字节数
	CaptureErrors atomic.Int64 // 采集失败次数

	// 采集滞后：最近一次行变更或已识别 DDL 在处理时距源库事件时间的秒数。
	replicationDelay atomic.Int64

	// 上传端（日志 -> Doris，即 Doris.StreamLoad）
	UploadRows    atomic.Int64 // 累计上传行数
	UploadBytes   atomic.Int64 // 累计上传字节数
	UploadFiles   atomic.Int64 // 累计上传文件数
	UploadErrors  atomic.Int64 // 上传失败次数
	UploadTotalMs atomic.Int64 // 上传累计耗时（毫秒）
	uploadMaxMs   atomic.Int64 // 上传单次最大耗时（毫秒）

	// DDL 结构变更
	DDLCount    atomic.Int64 // 累计处理 DDL 次数
	DDLErrors   atomic.Int64 // DDL 处理失败次数
	CreateTable atomic.Int64 // 建表次数
	AlterTable  atomic.Int64 // 改表次数
	DropTable   atomic.Int64 // 删表次数

	// 日志扫描错误和待消费日志积压。
	ScanErrors     atomic.Int64 // 日志文件解析失败次数
	pendingFiles   atomic.Int64 // 待消费日志文件数
	pendingBytes   atomic.Int64 // 待消费日志字节数
	oldestFileNano atomic.Int64 // 最老待消费文件的落盘时间戳（文件名 UnixNano，0 表示无积压）
	fileMu         sync.Mutex
	fileTimes      []int64 // 按落盘时间排序，删除队首后可直接取得下一个最老文件。

	// 最后一次采集或消费活动的时间（Unix 秒）。
	lastActive atomic.Int64
}

// NewMonitor 创建一个监控器，记录启动时间。
func NewMonitor() *Monitor {
	return &Monitor{
		startedAt: time.Now(),
		instances: make(map[InstanceId]*instanceMetrics),
	}
}

// Register 登记源实例；首个登记的实例即默认监控对象（Snapshot 返回它的指标）。
// 未显式登记时，首次埋点的实例自动成为默认对象。
func (m *Monitor) Register(id InstanceId) {
	if m == nil {
		return
	}
	m.ensure(id)
	if m.firstSet.CompareAndSwap(false, true) {
		m.firstId.Store(int64(id))
	}
}

// FirstInstanceId 返回第一个登记的源实例 ID；未登记时返回 0。
func (m *Monitor) FirstInstanceId() InstanceId {
	if m == nil || !m.firstSet.Load() {
		return 0
	}
	return InstanceId(m.firstId.Load())
}

// InstanceIds 返回已登记的源实例 ID 列表（升序，供监控每个源实例时枚举）。
func (m *Monitor) InstanceIds() []InstanceId {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	ids := make([]InstanceId, 0, len(m.instances))
	for id := range m.instances {
		ids = append(ids, id)
	}
	m.mu.RUnlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// ensure 惰性创建并返回实例指标（map 只增不删，返回的指针终身有效）。
func (m *Monitor) ensure(id InstanceId) *instanceMetrics {
	m.mu.RLock()
	im := m.instances[id]
	m.mu.RUnlock()
	if im != nil {
		return im
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if im = m.instances[id]; im == nil {
		im = &instanceMetrics{}
		m.instances[id] = im
	}
	return im
}

// touch 刷新实例最后活跃时间。
func (m *Monitor) touch(im *instanceMetrics) {
	im.lastActive.Store(time.Now().Unix())
}

// Remove 移除实例及其全部指标；若移除的是默认监控对象，则最小剩余实例接替。
func (m *Monitor) Remove(id InstanceId) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if im := m.instances[id]; im != nil {
		m.pendingFiles.Add(-im.pendingFiles.Load())
	}
	delete(m.instances, id)
	m.mu.Unlock()
	if m.firstSet.Load() && m.firstId.Load() == int64(id) {
		m.reselectFirst()
	}
}

// Reset 清零实例指标（保留实例登记与默认对象身份），供实例重连后重新统计。
func (m *Monitor) Reset(id InstanceId) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if im := m.instances[id]; im != nil {
		m.pendingFiles.Add(-im.pendingFiles.Load())
	}
	m.instances[id] = &instanceMetrics{}
	m.mu.Unlock()
}

// reselectFirst 重新选择默认监控对象（最小剩余实例）；无剩余实例时清除默认对象，
// 下一次埋点的实例自动成为默认对象。
func (m *Monitor) reselectFirst() {
	m.mu.RLock()
	var first InstanceId
	for id := range m.instances {
		if first == 0 || id < first {
			first = id
		}
	}
	m.mu.RUnlock()
	m.firstId.Store(int64(first))
	if first == 0 {
		m.firstSet.Store(false)
	}
}

// Capture 记录采集指标（行数与转换后字节数）；首个埋点实例自动成为默认监控对象。
func (m *Monitor) Capture(id InstanceId, rows, bytes int64) {
	if m == nil {
		return
	}
	im := m.ensure(id)
	if m.firstSet.CompareAndSwap(false, true) {
		m.firstId.Store(int64(id))
	}
	im.CaptureRows.Add(rows)
	im.CaptureBytes.Add(bytes)
	m.touch(im)
}

// CaptureError 记录一次采集失败。
func (m *Monitor) CaptureError(id InstanceId) {
	if m == nil {
		return
	}
	im := m.ensure(id)
	im.CaptureErrors.Add(1)
	m.touch(im)
}

// ReplicationDelay 记录最近一次实际变更被处理时的采集滞后，单位为秒。
func (m *Monitor) ReplicationDelay(id InstanceId, seconds int64) {
	if m == nil {
		return
	}
	im := m.ensure(id)
	im.replicationDelay.Store(seconds)
	m.touch(im)
}

// Backlog 记录消费端日志积压（待消费文件数与字节数，oldestUnixNano 为最老文件的
// 落盘时间戳，0 表示无积压）。
func (m *Monitor) Backlog(id InstanceId, files, bytes int64, oldestUnixNano int64) {
	if m == nil {
		return
	}
	im := m.ensure(id)
	im.fileMu.Lock()
	defer im.fileMu.Unlock()
	im.fileTimes = nil
	old := im.pendingFiles.Swap(files)
	m.pendingFiles.Add(files - old)
	im.pendingBytes.Store(bytes)
	im.oldestFileNano.Store(oldestUnixNano)
}

// LogFileAdded 登记初始化扫描到的存量文件。
func (m *Monitor) LogFileAdded(id InstanceId, nano, size int64) {
	im := m.ensure(id)
	im.fileMu.Lock()
	defer im.fileMu.Unlock()
	m.addLogFile(im, nano, size)
}

func (m *Monitor) addLogFile(im *instanceMetrics, nano, size int64) {
	n := len(im.fileTimes)
	if n > 0 && nano <= im.fileTimes[n-1] {
		var found bool
		n, found = slices.BinarySearch(im.fileTimes, nano)
		if found {
			return // 初始化期间已由 Canal 登记。
		}
	}
	im.fileTimes = slices.Insert(im.fileTimes, n, nano)
	im.oldestFileNano.Store(im.fileTimes[0])
	im.pendingBytes.Add(size)
	im.pendingFiles.Add(1)
	m.pendingFiles.Add(1)
}

// LogFileRemoved 仅在 Doris 成功删除日志后扣减。
func (m *Monitor) LogFileRemoved(id InstanceId, nano, size int64) {
	if m == nil {
		return
	}
	im := m.ensure(id)
	im.fileMu.Lock()
	defer im.fileMu.Unlock()
	if len(im.fileTimes) == 0 {
		return
	}
	if im.fileTimes[0] != nano {
		// 保留前面解析失败的文件，避免每次都搬移整个积压队列。
		i, ok := slices.BinarySearch(im.fileTimes, nano)
		if !ok {
			return
		}
		copy(im.fileTimes[1:i+1], im.fileTimes[:i])
	}
	im.fileTimes = im.fileTimes[1:]
	if len(im.fileTimes) == 0 {
		im.fileTimes = nil
		im.oldestFileNano.Store(0)
	} else {
		im.oldestFileNano.Store(im.fileTimes[0])
	}
	im.pendingBytes.Add(-size)
	im.pendingFiles.Add(-1)
	m.pendingFiles.Add(-1)
}

// ScanError 记录一次日志文件扫描/解析失败。
func (m *Monitor) ScanError(id InstanceId) {
	if m == nil {
		return
	}
	im := m.ensure(id)
	im.ScanErrors.Add(1)
	m.touch(im)
}

// Upload 记录一次成功上传（文件数、字节数、行数与耗时毫秒）。
func (m *Monitor) Upload(id InstanceId, files, bytes, rows, ms int64) {
	if m == nil {
		return
	}
	im := m.ensure(id)
	im.UploadFiles.Add(files)
	im.UploadBytes.Add(bytes)
	im.UploadRows.Add(rows)
	im.UploadTotalMs.Add(ms)
	for {
		max := im.uploadMaxMs.Load()
		if ms <= max || im.uploadMaxMs.CompareAndSwap(max, ms) {
			break
		}
	}
	m.touch(im)
}

// UploadError 记录一次上传失败。
func (m *Monitor) UploadError(id InstanceId) {
	if m == nil {
		return
	}
	im := m.ensure(id)
	im.UploadErrors.Add(1)
	m.touch(im)
}

// DDL 记录一次 DDL 处理，按动作细分计数（其余 DDL 仅累计总数）。
func (m *Monitor) DDL(id InstanceId, action ddl.Action) {
	if m == nil {
		return
	}
	im := m.ensure(id)
	im.DDLCount.Add(1)
	switch action {
	case ddl.ActionCreateTable:
		im.CreateTable.Add(1)
	case ddl.ActionAlterTable:
		im.AlterTable.Add(1)
	case ddl.ActionDropTable:
		im.DropTable.Add(1)
	}
	m.touch(im)
}

// DDLError 记录一次 DDL 处理失败。
func (m *Monitor) DDLError(id InstanceId) {
	if m == nil {
		return
	}
	im := m.ensure(id)
	im.DDLErrors.Add(1)
	m.touch(im)
}

// Snapshot 返回监控器某一实例的不可变快照。
type Snapshot struct {
	InstanceId    InstanceId `json:"instanceId"`    // 源实例 ID
	UptimeSeconds int64      `json:"uptimeSeconds"` // 运行时长（秒）

	CaptureRows   int64 `json:"captureRows"`   // 累计采集行数
	CaptureBytes  int64 `json:"captureBytes"`  // 累计采集字节数
	CaptureErrors int64 `json:"captureErrors"` // 采集失败次数

	ReplicationDelaySeconds int64 `json:"replicationDelaySeconds"` // 最近一次变更的采集滞后秒数，尚未采样时为 0

	UploadRows   int64 `json:"uploadRows"`   // 累计上传行数
	UploadBytes  int64 `json:"uploadBytes"`  // 累计上传字节数
	UploadFiles  int64 `json:"uploadFiles"`  // 累计上传文件数
	UploadErrors int64 `json:"uploadErrors"` // 上传失败次数
	UploadAvgMs  int64 `json:"uploadAvgMs"`  // 上传平均耗时（毫秒）
	UploadMaxMs  int64 `json:"uploadMaxMs"`  // 上传最大耗时（毫秒）

	DDLCount    int64 `json:"ddlCount"`    // 累计 DDL 次数
	DDLErrors   int64 `json:"ddlErrors"`   // DDL 失败次数
	CreateTable int64 `json:"createTable"` // 建表次数
	AlterTable  int64 `json:"alterTable"`  // 改表次数
	DropTable   int64 `json:"dropTable"`   // 删表次数

	ScanErrors     int64 `json:"scanErrors"`     // 日志文件解析失败次数
	PendingFiles   int64 `json:"pendingFiles"`   // 待消费日志文件数
	PendingBytes   int64 `json:"pendingBytes"`   // 待消费日志字节数
	PendingSeconds int64 `json:"pendingSeconds"` // 消费滞后秒数（最老待消费文件落盘时间 vs 当前，0 表示无积压）

	LastActiveSeconds int64 `json:"lastActiveSeconds"` // 距离最后活跃的秒数，-1 表示尚无活动
}

// Snapshot 返回第一个登记的源实例（默认监控对象）的快照；无实例时返回零值。
func (m *Monitor) Snapshot() Snapshot {
	if m == nil || !m.firstSet.Load() {
		return Snapshot{}
	}
	return m.SnapshotOf(InstanceId(m.firstId.Load()))
}

// SnapshotAll 返回全部实例的快照列表（按实例 ID 升序），供监控面板一次拉取。
func (m *Monitor) SnapshotAll() []Snapshot {
	if m == nil {
		return nil
	}
	ids := m.InstanceIds()
	snapshots := make([]Snapshot, 0, len(ids))
	for _, id := range ids {
		snapshots = append(snapshots, m.SnapshotOf(id))
	}
	return snapshots
}

// SnapshotOf 返回指定源实例的监控快照；实例不存在时返回零值。
func (m *Monitor) SnapshotOf(id InstanceId) Snapshot {
	if m == nil {
		return Snapshot{}
	}
	m.mu.RLock()
	im := m.instances[id]
	m.mu.RUnlock()
	if im == nil {
		return Snapshot{}
	}

	snapshot, _ := m.snapshot(id, im, time.Now())
	return snapshot
}

func (m *Monitor) snapshot(id InstanceId, im *instanceMetrics, now time.Time) (Snapshot, int64) {
	uploadTotal := im.UploadTotalMs.Load()
	uploadCount := im.UploadFiles.Load()
	lastActive := im.lastActive.Load()
	oldestNano := im.oldestFileNano.Load()

	s := Snapshot{
		InstanceId:              id,
		UptimeSeconds:           int64(now.Sub(m.startedAt).Seconds()),
		CaptureRows:             im.CaptureRows.Load(),
		CaptureBytes:            im.CaptureBytes.Load(),
		CaptureErrors:           im.CaptureErrors.Load(),
		ReplicationDelaySeconds: im.replicationDelay.Load(),
		UploadRows:              im.UploadRows.Load(),
		UploadBytes:             im.UploadBytes.Load(),
		UploadFiles:             uploadCount,
		UploadErrors:            im.UploadErrors.Load(),
		UploadMaxMs:             im.uploadMaxMs.Load(),
		DDLCount:                im.DDLCount.Load(),
		DDLErrors:               im.DDLErrors.Load(),
		CreateTable:             im.CreateTable.Load(),
		AlterTable:              im.AlterTable.Load(),
		DropTable:               im.DropTable.Load(),
		ScanErrors:              im.ScanErrors.Load(),
		PendingFiles:            im.pendingFiles.Load(),
		PendingBytes:            im.pendingBytes.Load(),
		LastActiveSeconds:       -1,
	}
	if uploadCount > 0 {
		s.UploadAvgMs = uploadTotal / uploadCount
	}
	if oldestNano > 0 {
		if seconds := now.Unix() - oldestNano/int64(time.Second); seconds > 0 {
			s.PendingSeconds = seconds
		}
	}
	if lastActive > 0 {
		s.LastActiveSeconds = max(0, now.Unix()-lastActive)
	}
	return s, uploadTotal
}

// SnapshotTotal 返回全部实例的 Doris 侧汇总快照。上传平均耗时按文件计算，
// 最大耗时与积压时长取最大，活跃时间取最近。
func (m *Monitor) SnapshotTotal() Snapshot {
	if m == nil {
		return Snapshot{}
	}
	now := time.Now()
	total := Snapshot{
		UptimeSeconds:     int64(now.Sub(m.startedAt).Seconds()),
		PendingFiles:      m.pendingFiles.Load(),
		LastActiveSeconds: -1,
	}
	var uploadTotalMs int64
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id, im := range m.instances {
		snap, uploadMs := m.snapshot(id, im, now)
		total.UploadRows += snap.UploadRows
		total.UploadBytes += snap.UploadBytes
		total.UploadFiles += snap.UploadFiles
		total.UploadErrors += snap.UploadErrors
		total.ScanErrors += snap.ScanErrors
		uploadTotalMs += uploadMs
		total.UploadMaxMs = max(total.UploadMaxMs, snap.UploadMaxMs)
		total.PendingBytes += snap.PendingBytes
		total.PendingSeconds = max(total.PendingSeconds, snap.PendingSeconds)
		if snap.LastActiveSeconds >= 0 && (total.LastActiveSeconds < 0 || snap.LastActiveSeconds < total.LastActiveSeconds) {
			total.LastActiveSeconds = snap.LastActiveSeconds
		}
	}
	if total.UploadFiles > 0 {
		total.UploadAvgMs = uploadTotalMs / total.UploadFiles
	}
	return total
}
