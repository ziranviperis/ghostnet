package peer

import (
	"slices"
	"strings"
	"sync"
	"time"
)

// Peer 描述局域网内一个已知节点及其最近一次活跃信息。
type Peer struct {
	ID       string
	Name     string
	Addr     string
	LastSeen time.Time
}

// Store 是并发安全的节点表，读写由读写锁保护。
type Store struct {
	mu sync.RWMutex
	m  map[string]Peer
}

// NewStore 创建空的节点表。
// @return 已初始化内部 map 的 Store
func NewStore() *Store {
	return &Store{m: make(map[string]Peer)}
}

// Upsert 插入或覆盖一个节点记录。
// @param  p 待写入的节点，以其 ID 作为键
// 注意：整条覆盖。新增地址必须先 Snapshot、合并、再 Upsert。
func (s *Store) Upsert(p Peer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[p.ID] = p
}

// Snapshot 返回当前所有节点的副本，调用方修改结果不影响内部状态。
// @return 节点切片副本，按 ID 升序排列
func (s *Store) Snapshot() []Peer {
	s.mu.RLock()

	out := make([]Peer, 0, len(s.m))
	for _, p := range s.m {
		out = append(out, p)
	}
	s.mu.RUnlock()

	slices.SortFunc(out, func(a, b Peer) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// Expire 移除 LastSeen 早于 timeout 的节点，并返回被移除的数量。
// 使用同一时刻 now 作为比较基准，避免遍历期间逐项取时间造成边界不一致。
// @param  timeout 节点存活超时时间；非正数会使所有节点立即过期
// @return 被移除的节点数
func (s *Store) Expire(timeout time.Duration) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	cutoff := time.Now().Add(-timeout)
	removed := 0
	for id, p := range s.m {
		if p.LastSeen.Before(cutoff) {
			delete(s.m, id)
			removed++
		}
	}
	return removed
}
