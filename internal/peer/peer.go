// Package peer 维护「当前网络里都有谁」的节点表。
//
// 一个节点可以同时挂多个地址，而每个地址的来源不同、过期策略也不同：发现层听到的
// 地址在静默之后就该消失，用户手动添加的地址则一直留到用户自己删。所以表里存的
// 不是一个地址字符串，而是一组带来源与新鲜度的 Endpoint。
//
// 写入是逐条合并（Observe），不是整条覆盖——整条覆盖会让每一次广播都把用户手动加
// 的地址冲掉，也会让将来加进来的状态字段每 3 秒被清零一次。
//
// 表是并发安全的：发现层会从多条网卡的 goroutine 并发写入，界面侧随时可能读取快照，
// 因此所有读写都走 sync.RWMutex。Snapshot 返回深拷贝，调用方修改结果不会影响表内
// 状态。
package peer

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ziranviperis/ghostnet/internal/transport"
)

// Source 说明一个地址是怎么进表的。它唯一的职责是决定这个地址什么时候过期。
type Source uint8

const (
	// SourceAnnounce 表示地址来自发现层的广播：不再广播就该被淘汰。
	SourceAnnounce Source = 1

	// SourceManual 表示地址是用户手动添加的：不会自己消失。
	SourceManual Source = 2
)

// Endpoint 是某个节点的一个可达地址，连同它从哪儿来、多久没被听到。
type Endpoint struct {
	transport.Endpoint

	Source   Source
	LastSeen time.Time
}

// Peer 是一个已知节点。
//
// 这里**没有**「在线」这个字段，也不是漏了。在线是我们推导出来的一个可能撒谎的状态：
// 它要么过期（说在线其实断了），要么撒谎（说离线其实好好的）。界面只呈现两类原始
// 事实：最后一次说话是什么时候，以及最后一次询问对方是什么时候、结果如何。用户自己
// 会读这些，我们再替他判断一遍是多余的。
type Peer struct {
	ID        string
	Name      string
	Endpoints []Endpoint

	// LastSpoke 是最后一次**成功**收或发消息的时刻。
	//
	// 失败不算：一条没送出去的消息不是「说过话」。
	LastSpoke time.Time
}

// LastSeen 返回这个节点最近一次在任何地址上被听到的时刻。
//
// 它是个派生量：一个节点挂了多个地址时，每个地址各自的新鲜度不同，所以节点本身
// 不持有时间戳。没有任何地址时返回零值。
func (p Peer) LastSeen() time.Time {
	var newest time.Time
	for _, ep := range p.Endpoints {
		if ep.LastSeen.After(newest) {
			newest = ep.LastSeen
		}
	}
	return newest
}

// SpokeAt 更新最后一次说话的时刻；早于已有记录的时刻被忽略。
//
// 收和发都调用它，所以它取的是两者的最大值——排序键只该往前走。
func (p *Peer) SpokeAt(at time.Time) {
	if at.After(p.LastSpoke) {
		p.LastSpoke = at
	}
}

// HasManual 报告这个节点是否挂着用户手动登记的地址。
//
// 手动地址不会因为静默而消失，所以它是「用户固定过这个人」的证据，而不是「对方在线」
// 的证据。它决定这个节点会不会在过期扫描里被删掉，以及启动时要不要主动问一次。
func (p Peer) HasManual() bool {
	for _, ep := range p.Endpoints {
		if ep.Source == SourceManual {
			return true
		}
	}
	return false
}

// Candidates 返回按优先级排好的可拨号地址。
//
// 顺序是「announce 优先，其次 manual」；同一来源内按新鲜度降序——越晚听到的越可能
// 还活着。这个顺序还会在拨号层被进一步调整（比如把上次成功的地址提到最前），但
// 那属于拨号器的现场状态，不写回这里。
func (p Peer) Candidates() []Endpoint {
	out := slices.Clone(p.Endpoints)
	slices.SortStableFunc(out, func(a, b Endpoint) int {
		if ra, rb := sourceRank(a.Source), sourceRank(b.Source); ra != rb {
			return cmp.Compare(ra, rb)
		}
		// 降序：b 比 a 新时返回负数，让它排在前面。
		return b.LastSeen.Compare(a.LastSeen)
	})
	return out
}

// Primary 返回当前最适合拨号的那一个地址。
func (p Peer) Primary() (Endpoint, bool) {
	c := p.Candidates()
	if len(c) == 0 {
		return Endpoint{}, false
	}
	return c[0], true
}

// sourceRank 给来源排优先级，数值越小越优先。
func sourceRank(s Source) int {
	switch s {
	case SourceAnnounce:
		return 0
	case SourceManual:
		return 1
	default:
		return 2
	}
}

// Observation 是发现层的一次观测：刚才在某个地址上听到了某个节点。
type Observation struct {
	ID   string
	Name string
	Addr transport.Endpoint
	At   time.Time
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

// Observe 记录一次发现层观测。
//
// 三条规则，每一条都对应一个真实会踩到的坑：
//
//   - 同一个地址（按 Key 判断）已经存在时，只刷新新鲜度；
//   - 已经存在且来源是 manual 的地址，**保持 manual**——用户明确加过的地址，不能
//     因为听到一次广播就变成会过期的东西；
//   - 否则作为 announce 地址追加。
//
// 名字取最近一次非空的自报值：对端改名会反映出来，但一次空名字的报文不会把它抹掉。
func (s *Store) Observe(o Observation) {
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.m[o.ID]
	p.ID = o.ID
	if o.Name != "" {
		p.Name = o.Name
	}

	key := o.Addr.Key()
	for i := range p.Endpoints {
		if p.Endpoints[i].Key() == key {
			p.Endpoints[i].LastSeen = o.At
			s.m[o.ID] = p
			return
		}
	}

	p.Endpoints = append(p.Endpoints, Endpoint{
		Endpoint: o.Addr,
		Source:   SourceAnnounce,
		LastSeen: o.At,
	})
	s.m[o.ID] = p
}

// AddManual 登记一个用户手动添加的地址。
//
// 这类地址不会自动过期：用户没删，它就一直在这儿。它与 Observe 的关系是这一步最
// 容易写错的地方——见 Observe 的第二条规则。
func (s *Store) AddManual(id, name string, ep transport.Endpoint) {
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.m[id]
	p.ID = id
	if name != "" {
		p.Name = name
	}

	key := ep.Key()
	for i := range p.Endpoints {
		if p.Endpoints[i].Key() == key {
			// 已经是手动加的，只更新登记时间。
			p.Endpoints[i].LastSeen = time.Now()
			s.m[id] = p
			return
		}
	}

	p.Endpoints = append(p.Endpoints, Endpoint{
		Endpoint: ep,
		Source:   SourceManual,
		LastSeen: time.Now(),
	})
	s.m[id] = p
}

// MarkSpoke 记下与某个节点最后一次成功交换消息的时刻。
//
// 只该在真正成功之后调用：一条没送出去的消息不是「说过话」。节点不在表里时什么也不
// 做——聊天记录里有、但节点已被淘汰的情况不值得为它凭空造一条记录出来。
func (s *Store) MarkSpoke(id string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.m[id]
	if !ok {
		return
	}
	p.SpokeAt(at)
	s.m[id] = p
}

// Snapshot 返回当前所有节点的深拷贝，按 ID 升序排列。
//
// Endpoints 是切片，只复制结构体会让它和表内共享底层数组，所以这里逐条克隆。
func (s *Store) Snapshot() []Peer {
	s.mu.RLock()

	out := make([]Peer, 0, len(s.m))
	for _, p := range s.m {
		p.Endpoints = slices.Clone(p.Endpoints)
		out = append(out, p)
	}
	s.mu.RUnlock()

	slices.SortFunc(out, func(a, b Peer) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// Expire 淘汰不再新鲜的 announce 地址，返回因此被整体移除的节点数。
//
// 只有 SourceAnnounce 的地址会过期：手动添加的地址不会自己消失。一个节点只要还剩
// 任何地址就保留；一个都不剩才删掉整条记录。
//
// 遍历以同一时刻作为比较基准，避免逐项取时间造成边界不一致。
func (s *Store) Expire(timeout time.Duration) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	cutoff := time.Now().Add(-timeout)
	removed := 0
	for id, p := range s.m {
		kept := p.Endpoints[:0]
		for _, ep := range p.Endpoints {
			if ep.Source == SourceAnnounce && ep.LastSeen.Before(cutoff) {
				continue
			}
			kept = append(kept, ep)
		}
		if len(kept) == 0 {
			delete(s.m, id)
			removed++
			continue
		}
		p.Endpoints = kept
		s.m[id] = p
	}
	return removed
}
