package hcdc

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-mysql-org/go-mysql/mysql"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/canal"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/doris"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

type Config struct {
	LogDir      string         `yaml:"LogDir"`
	LogInterval time.Duration  `yaml:"LogInterval"`
	Canals      []canal.Config `yaml:"Canals"`
	Doris       *doris.Config  `yaml:"Doris"`
}

const DefaultLogInterval = time.Second

// ResolveLogDir 返回所有 Canal 和 Doris 共用的日志目录。
// 旧配置可以继续使用子项的 LogDir，前提是所填目录一致。
func (c *Config) ResolveLogDir(fallback string) (string, error) {
	if c.LogDir != "" {
		return c.LogDir, nil
	}

	var dir string
	if c.Doris != nil && strings.TrimSpace(c.Doris.LogDir) != "" {
		abs, err := filepath.Abs(c.Doris.LogDir)
		if err != nil {
			return "", err
		}
		dir = abs
	}
	for _, source := range c.Canals {
		if strings.TrimSpace(source.LogDir) == "" {
			continue
		}
		abs, err := filepath.Abs(source.LogDir)
		if err != nil {
			return "", err
		}
		if dir == "" {
			dir = abs
		} else if dir != abs {
			return "", fmt.Errorf("conflicting log directories (%q and %q for instance %d); set the top-level LogDir", dir, source.LogDir, source.InstanceId)
		}
	}
	if dir == "" {
		dir = fallback
	}
	return dir, nil
}

// ResolveLogInterval 返回 Canal 切隔日志与 Doris 扫描日志共用的间隔。
// 未设置顶层 LogInterval 时，旧配置中所有已填写的间隔必须一致。
func (c *Config) ResolveLogInterval(fallback time.Duration) (time.Duration, error) {
	interval := c.LogInterval
	if interval == 0 {
		if c.Doris != nil {
			interval = c.Doris.ScanInterval
		}
		for _, source := range c.Canals {
			if source.Duration == 0 {
				continue
			}
			if interval != 0 && interval != source.Duration {
				return 0, fmt.Errorf("conflicting log intervals (%s and %s for instance %d); set the top-level LogInterval", interval, source.Duration, source.InstanceId)
			}
			interval = source.Duration
		}
	}
	if interval == 0 {
		interval = fallback
	}
	if interval == 0 {
		interval = DefaultLogInterval
	}
	if interval < time.Second {
		return 0, fmt.Errorf("LogInterval must be at least 1s (got %s)", interval)
	}
	return interval, nil
}

func (c *Config) validateInstanceIDs() error {
	ids := make(map[canal.InstanceId]struct{}, len(c.Canals))
	for _, source := range c.Canals {
		if _, exists := ids[source.InstanceId]; exists {
			return fmt.Errorf("duplicate source instance ID %d", source.InstanceId)
		}
		ids[source.InstanceId] = struct{}{}
	}
	return nil
}

func (c *Config) Validate(ctx context.Context) bool {
	if c == nil {
		hlog.Error(ctx, "config is nil")
		return false
	}
	if c.Doris == nil {
		hlog.Error(ctx, "config doris is nil")
		return false
	}
	if err := c.validateInstanceIDs(); err != nil {
		hlog.Error(ctx, "%v", err)
		return false
	}
	dir, err := c.ResolveLogDir("")
	if err != nil {
		hlog.Error(ctx, "%v", err)
		return false
	}
	interval, err := c.ResolveLogInterval(0)
	if err != nil {
		hlog.Error(ctx, "%v", err)
		return false
	}
	dorisConfig := *c.Doris
	dorisConfig.LogDir = dir
	dorisConfig.ScanInterval = interval
	if !dorisConfig.Validate(ctx) {
		return false
	}
	for _, source := range c.Canals {
		source.Duration = interval
		if !source.Validate(ctx) {
			return false
		}
	}
	return true
}

func (c *Config) Equal(other *Config) bool {
	if c == nil && other == nil {
		return true
	}
	if c == nil || other == nil {
		return false
	}
	if c.LogDir != other.LogDir || c.LogInterval != other.LogInterval || len(c.Canals) != len(other.Canals) {
		return false
	}
	for i := range c.Canals {
		if !c.Canals[i].Equal(&other.Canals[i]) {
			return false
		}
	}
	return c.Doris.Equal(other.Doris)

}

type Engine struct {
	ctx  context.Context
	cfg  *Config
	lock sync.RWMutex

	canals  map[canal.InstanceId]*canal.Canal
	doris   *doris.Doris
	monitor *canal.Monitor
}

// NewEngine 构造同步引擎：源端 canal 装配与启动由 Start 完成，
// Doris 端需在调用前完成 SetConfig（消费循环随之启动）。
func NewEngine(ctx context.Context) *Engine {
	return &Engine{
		ctx:     ctx,
		canals:  map[canal.InstanceId]*canal.Canal{},
		doris:   doris.NewDoris(ctx),
		monitor: canal.NewMonitor(),
	}
}

// SetConfig 配置同步引擎：源端 canal 装配与启动由 Start 完成，
func (e *Engine) SetConfig(ctx context.Context, cfg *Config) error {
	if cfg == nil || cfg.Doris == nil {
		return fmt.Errorf("missing Doris configuration")
	}
	if err := cfg.validateInstanceIDs(); err != nil {
		return err
	}
	logDir, err := cfg.ResolveLogDir("")
	if err != nil {
		return err
	}
	if strings.TrimSpace(logDir) == "" {
		return fmt.Errorf("LogDir cannot be empty")
	}
	logDir, err = filepath.Abs(logDir)
	if err != nil {
		return err
	}
	logInterval, err := cfg.ResolveLogInterval(0)
	if err != nil {
		return err
	}
	dorisConfig := *cfg.Doris
	dorisConfig.LogDir = logDir
	dorisConfig.ScanInterval = logInterval

	e.doris.SetMonitor(e.monitor)
	// Doris.SetConfig 会立即消费已有日志，须先统计存量。
	if err := e.doris.InitBacklog(logDir); err != nil {
		hlog.Warn(ctx, "Failed to initialize log backlog: %v", err)
	}
	if err := e.doris.SetConfig(ctx, &dorisConfig); err != nil {
		return err
	}

	for _, item := range cfg.Canals {
		item.LogDir = logDir
		item.Duration = logInterval
		c := canal.NewCanal(ctx)
		c.SetMonitor(e.monitor)

		position, err := e.doris.ReadLogPosition(ctx, item.InstanceId)
		if err != nil {
			return err
		}

		if len(position) > 0 {
			id, err := mysql.ParseGTIDSet(item.Flavor, position)
			if err != nil {
				return err
			}

			database, err := e.doris.ReadLogDatabase(ctx, item.InstanceId, id)
			if err != nil {
				return err
			}
			c.SetDatabase(database)
			c.SetGTID(id)
		}
		e.canals[item.InstanceId] = c
		err = c.SetConfig(ctx, &item)
		if err != nil {
			return err
		}
	}

	e.cfg = cfg
	return nil
}

// Canal 返回指定源实例的 canal 句柄（Start 装配后可用），未装配返回 nil。
func (e *Engine) Canal(instanceId canal.InstanceId) *canal.Canal {
	e.lock.RLock()
	defer e.lock.RUnlock()
	return e.canals[instanceId]
}

// GetMetrics 返回指定源实例的监控快照（采集/上传吞吐、错误、DDL 等指标）。
// 未指定实例时返回第一个登记的源实例（默认监控对象）的快照。
func (e *Engine) GetMetrics(instanceId canal.InstanceId) canal.Snapshot {
	if e.monitor == nil {
		return canal.Snapshot{}
	}
	if instanceId == 0 {
		return e.monitor.Snapshot()
	}
	return e.monitor.SnapshotOf(instanceId)
}

// InstanceInfo 源实例信息。
type InstanceInfo struct {
	InstanceId canal.InstanceId `json:"instanceId"` // 实例 ID
	Host       string           `json:"host"`       // 数据库主机地址
}

// GetInstances 返回配置的全部源实例信息（按实例 ID 升序），供监控面板枚举实例。
func (e *Engine) GetInstances() []InstanceInfo {
	if e.cfg == nil {
		return nil
	}
	list := make([]InstanceInfo, 0, len(e.cfg.Canals))
	for _, item := range e.cfg.Canals {
		list = append(list, InstanceInfo{InstanceId: item.InstanceId, Host: item.Host})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].InstanceId < list[j].InstanceId })
	return list
}

// PositionInfo 同步位点信息。
type PositionInfo struct {
	InstanceId    canal.InstanceId `json:"instanceId"`    // 源实例 ID
	PersistedGtid string           `json:"persistedGtid"` // Doris 已持久化位点（位点表记录）
	SyncedGtid    string           `json:"syncedGtid"`    // 内存同步位点（canal 当前 GTID）
}

// GetPosition 返回指定源实例的位点信息：持久化位点从 Doris 位点表读取，同步位点
// 为 canal 当前内存 GTID。未指定实例时使用默认监控对象（第一个登记的实例）。
func (e *Engine) GetPosition(ctx context.Context, instanceId canal.InstanceId) (PositionInfo, error) {
	instanceId = e.defaultInstance(instanceId)
	info := PositionInfo{InstanceId: instanceId}
	if instanceId == 0 {
		return info, nil
	}
	persisted, err := e.doris.ReadLogPosition(ctx, instanceId)
	info.PersistedGtid = persisted
	if c := e.Canal(instanceId); c != nil {
		info.SyncedGtid = c.SyncedGTIDSet().String()
	}
	return info, err
}

// SnapshotOverview 建表快照统计总览。
type SnapshotOverview struct {
	InstanceId canal.InstanceId     `json:"instanceId"` // 源实例 ID
	Total      int64                `json:"total"`      // 快照记录总数
	Schemas    []doris.SnapshotStat `json:"schemas"`    // 各库快照统计
}

// GetSnapshots 返回按库聚合的建表快照统计。instanceId 为 0 时汇总全部源实例
// （Doris 模块不区分实例），否则只统计指定实例。
func (e *Engine) GetSnapshots(ctx context.Context, instanceId canal.InstanceId) (SnapshotOverview, error) {
	overview := SnapshotOverview{InstanceId: instanceId, Schemas: []doris.SnapshotStat{}}
	stats, err := e.doris.ReadLogSnapshots(ctx, instanceId)
	if err != nil {
		return overview, err
	}
	overview.Schemas = stats
	for _, stat := range stats {
		overview.Total += stat.RowCount
	}
	return overview, nil
}

// defaultInstance 未指定实例时返回默认监控对象（第一个登记的实例）。
func (e *Engine) defaultInstance(instanceId canal.InstanceId) canal.InstanceId {
	if instanceId != 0 || e.monitor == nil {
		return instanceId
	}
	return e.monitor.FirstInstanceId()
}

// GetDorisMetrics 返回 Doris 模块的汇总指标快照（全部源实例上传/积压求和），
// 监控面板 Doris 模块不区分源实例。
func (e *Engine) GetDorisMetrics() canal.Snapshot {
	if e.monitor == nil {
		return canal.Snapshot{}
	}
	return e.monitor.SnapshotTotal()
}

// GetDorisPositions 返回全部源实例在 Doris 位点表的持久化位点列表（按实例 ID
// 升序），供监控面板 Doris 模块展示。
func (e *Engine) GetDorisPositions(ctx context.Context) ([]PositionInfo, error) {
	list, err := e.doris.ReadLogPositions(ctx)
	if err != nil {
		return nil, err
	}
	positions := make([]PositionInfo, 0, len(list))
	for _, item := range list {
		positions = append(positions, PositionInfo{InstanceId: item.InstanceId, PersistedGtid: item.Gtid})
	}
	return positions, nil
}
