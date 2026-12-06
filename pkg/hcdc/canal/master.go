package canal

import (
	stderrors "errors"
	"sync"

	"github.com/go-mysql-org/go-mysql/mysql"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

type masterInfo struct {
	sync.RWMutex

	pos mysql.Position

	gset mysql.GTIDSet

	timestamp uint32

	logger *hlog.Logger
}

func (m *masterInfo) Update(pos mysql.Position) {
	m.Lock()
	m.pos = pos
	m.Unlock()
}

func (m *masterInfo) UpdateTimestamp(ts uint32) {
	m.Lock()
	m.timestamp = ts
	m.Unlock()
}

func (m *masterInfo) UpdateGTIDSet(gset mysql.GTIDSet) {
	m.Lock()
	m.gset = gset
	m.Unlock()
}

func (m *masterInfo) Position() mysql.Position {
	m.RLock()
	defer m.RUnlock()

	return m.pos
}

func (m *masterInfo) Timestamp() uint32 {
	m.RLock()
	defer m.RUnlock()

	return m.timestamp
}

// emptyGTIDSet 空 GTID 集合：master 尚未设置 GTID 时 GTIDSet 返回该值而非 nil 接口，
// 外部对返回值调用 Contain/Equal/IsEmpty 等方法不会因 nil 接口调用而 panic。
// 与 flavor 无关；Equal/Contain/IsEmpty 与 go-mysql 各实现零值语义对齐：
// 空集与任何空集相等（自反）、包含空集（空真）且不包含非空集。
type emptyGTIDSet struct{}

func (emptyGTIDSet) String() string { return "" }

// Encode 返回非 nil 空切片（与 go-mysql 零值实现的 Encode 一致，返回 nil 会
// 让调用方误判编码失败）。
func (emptyGTIDSet) Encode() []byte { return []byte{} }

func (emptyGTIDSet) Equal(o mysql.GTIDSet) bool { return o != nil && o.IsEmpty() }
func (emptyGTIDSet) Contain(o mysql.GTIDSet) bool {
	return o != nil && o.IsEmpty()
}
func (emptyGTIDSet) Update(GTIDStr string) error {
	return stderrors.New("cannot update empty gtid set")
}
func (emptyGTIDSet) Clone() mysql.GTIDSet { return emptyGTIDSet{} }
func (emptyGTIDSet) IsEmpty() bool        { return true }

func (m *masterInfo) GTIDSet() mysql.GTIDSet {
	m.RLock()
	defer m.RUnlock()

	if m.gset == nil {
		return emptyGTIDSet{}
	}
	return m.gset.Clone()
}
