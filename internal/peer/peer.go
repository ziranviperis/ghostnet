// Package peer 维护"当前局域网里都有谁"的节点表。
//
// 表是并发安全的：发现层会从多条网卡的 goroutine 并发写入，界面侧随时可能读取
// 快照，因此所有读写都走 sync.RWMutex。Upsert 是整条覆盖而非字段合并，Snapshot
// 返回副本，调用方修改结果不会影响表内状态。
//
// 一个节点只保留一个地址。同一节点从多张网卡被听到时会互相覆盖，合并策略留给
// 调用方决定——这一层只负责"按 ID 存一条最新线索"。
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

// NewStore 创建一张空的节点表。
func NewStore() *Store {
	return &Store{m: make(map[string]Peer)}
}

// Upsert 以 p.ID 为键插入或覆盖一个节点记录。
//
// 注意：写入是整条覆盖。要追加地址，必须先 Snapshot、合并、再 Upsert。
func (s *Store) Upsert(p Peer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[p.ID] = p
}

// Snapshot 返回当前所有节点的副本，按 ID 升序排列。
//
// 调用方修改返回值不会影响 Store 的内部状态。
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
//
// 遍历以同一时刻作为比较基准，避免逐项取时间造成边界不一致。
// timeout 为非正数时所有节点都会立即过期。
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
