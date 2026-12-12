package canal

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strconv"
)

// dumpProgress dump 断点进度：记录已完成表的快照位点。dump 中途退出重启时，
// 已完成的表跳过重新全量，仅对剩余表 dump；增量续传从 MinGTID（最旧表位点）开始，
// 覆盖已完成表在两次快照之间的变更，重复区间由消费端 MERGE 幂等兜底。
type dumpProgress struct {
	Tables  map[string]string `json:"tables"`  // "schema.table" → 该表 dump 完成时的快照 GTID
	MinGTID string            `json:"minGtid"` // 全部已完成表的最旧快照位点（syncer 续传起点）
}

// dumpProgressFile 进度文件路径：与日志同目录，避开消费端的 *.log 扫描。
func dumpProgressFile(logDir string, id InstanceId) string {
	return filepath.Join(logDir, "dump_"+strconv.FormatInt(int64(id), 10)+".progress")
}

// has 判断表是否已完成 dump。
func (p *dumpProgress) has(schema, table string) bool {
	if p == nil {
		return false
	}
	_, ok := p.Tables[schema+"."+table]
	return ok
}

// mark 记录表 dump 完成并原子落盘。同一轮 dump 内所有表共享同一快照位点，
// MinGTID 仅首次写入；断点续传轮追加新表时保留旧的最旧位点。
func (p *dumpProgress) mark(logDir string, id InstanceId, schema, table string, gtid string) error {
	if p.Tables == nil {
		p.Tables = make(map[string]string)
	}
	p.Tables[schema+"."+table] = gtid
	if p.MinGTID == "" {
		p.MinGTID = gtid
	}
	return p.save(logDir, id)
}

// loadDumpProgress 读取进度文件，不存在或损坏时返回空进度（全部表重新 dump）。
func loadDumpProgress(logDir string, id InstanceId) *dumpProgress {
	p := &dumpProgress{}
	data, err := os.ReadFile(dumpProgressFile(logDir, id))
	if err != nil {
		return p
	}
	if err := json.Unmarshal(data, p); err != nil {
		return p
	}
	return p
}

// save 原子写进度文件（temp + rename，与日志文件落盘模式一致）。
func (p *dumpProgress) save(logDir string, id InstanceId) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return err
	}
	temp := dumpProgressFile(logDir, id) + ".temp"
	if err := os.WriteFile(temp, data, 0644); err != nil {
		return err
	}
	return os.Rename(temp, dumpProgressFile(logDir, id))
}

// removeDumpProgress 删除进度文件：dump 完整完成后进度不再需要；删除后若位点
// 保存前再次崩溃，重启位点为空且无进度，重新全量（正确但多传一轮）。
func removeDumpProgress(logDir string, id InstanceId) {
	_ = os.Remove(dumpProgressFile(logDir, id))
}
