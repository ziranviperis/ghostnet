package peer

import (
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ziranviperis/ghostnet/internal/transport"
)

// ep 构造一个 tcp 地址。
func ep(addr string) transport.Endpoint {
	return transport.Endpoint{Network: transport.NetworkTCP, Addr: addr}
}

// observe 记录一次观测，省掉重复的字段名。
func observe(s *Store, id, name, addr string, at time.Time) {
	s.Observe(Observation{ID: id, Name: name, Addr: ep(addr), At: at})
}

// onlyPeer 断言表里恰好一个节点并返回它。
func onlyPeer(t *testing.T, s *Store) Peer {
	t.Helper()
	snap := s.Snapshot()
	if len(snap) != 1 {
		t.Fatalf("期望 1 个节点，实际 %d 个", len(snap))
	}
	return snap[0]
}

// TestObserveCreatesPeer 验证首次观测建出一个带地址的节点。
func TestObserveCreatesPeer(t *testing.T) {
	s := NewStore()
	now := time.Now()
	observe(s, "a", "alpha", "10.0.0.1:9000", now)

	p := onlyPeer(t, s)
	if p.ID != "a" || p.Name != "alpha" {
		t.Errorf("节点是 %+v", p)
	}
	if len(p.Endpoints) != 1 {
		t.Fatalf("期望 1 个地址，实际 %d 个", len(p.Endpoints))
	}

	got := p.Endpoints[0]
	if got.Addr != "10.0.0.1:9000" || got.Network != transport.NetworkTCP {
		t.Errorf("地址是 %+v", got.Endpoint)
	}
	if got.Source != SourceAnnounce {
		t.Errorf("来源是 %v，期望 announce", got.Source)
	}
	if !got.LastSeen.Equal(now) {
		t.Errorf("时间戳是 %v，期望 %v", got.LastSeen, now)
	}
}

// TestObserveSameAddressRefreshesInsteadOfDuplicating 验证同一地址重复观测只刷新时间。
func TestObserveSameAddressRefreshesInsteadOfDuplicating(t *testing.T) {
	s := NewStore()
	first := time.Now().Add(-time.Minute)
	second := time.Now()

	observe(s, "a", "alpha", "10.0.0.1:9000", first)
	observe(s, "a", "alpha", "10.0.0.1:9000", second)

	p := onlyPeer(t, s)
	if len(p.Endpoints) != 1 {
		t.Fatalf("期望仍只有 1 个地址，实际 %d 个", len(p.Endpoints))
	}
	if !p.Endpoints[0].LastSeen.Equal(second) {
		t.Errorf("时间戳是 %v，期望被刷新为 %v", p.Endpoints[0].LastSeen, second)
	}
}

// TestObserveMergesDifferentAddresses 验证同一节点的不同地址会合并，而不是互相覆盖。
//
// 这正是旧实现最大的问题：整条覆盖，多网卡的节点每 3 秒在两个地址之间跳。
func TestObserveMergesDifferentAddresses(t *testing.T) {
	s := NewStore()
	now := time.Now()

	observe(s, "a", "alpha", "10.0.0.1:9000", now)
	observe(s, "a", "alpha", "192.168.1.7:9000", now)

	p := onlyPeer(t, s)
	if len(p.Endpoints) != 2 {
		t.Fatalf("期望 2 个地址，实际 %d 个：%+v", len(p.Endpoints), p.Endpoints)
	}
}

// TestObserveKeepsNameWhenAnnounceOmitsIt 验证一次不带名字的报文不会抹掉已知名字。
func TestObserveKeepsNameWhenAnnounceOmitsIt(t *testing.T) {
	s := NewStore()
	now := time.Now()

	observe(s, "a", "alpha", "10.0.0.1:9000", now)
	observe(s, "a", "", "10.0.0.2:9000", now)

	if p := onlyPeer(t, s); p.Name != "alpha" {
		t.Errorf("名字变成了 %q，期望保留 alpha", p.Name)
	}
}

// TestObserveDoesNotDemoteManualEndpoint 是这一步最关键的一条。
//
// 用户手动加过的地址，即使后来也从广播里被听到了，**仍然是手动地址**：不能因为
// 一次广播就让它变成会过期的东西，否则用户加完节点、对方一停播它就消失了。
func TestObserveDoesNotDemoteManualEndpoint(t *testing.T) {
	s := NewStore()
	s.AddManual("a", "alpha", ep("10.0.0.1:9000"))

	// 同一个地址随后被广播听到，而且时间戳很旧。
	observe(s, "a", "alpha", "10.0.0.1:9000", time.Now().Add(-time.Hour))

	p := onlyPeer(t, s)
	if len(p.Endpoints) != 1 {
		t.Fatalf("期望仍只有 1 个地址，实际 %d 个", len(p.Endpoints))
	}
	if p.Endpoints[0].Source != SourceManual {
		t.Fatalf("来源被降级成了 %v，期望仍是 manual", p.Endpoints[0].Source)
	}

	// 过期扫描不能把它清掉。
	if removed := s.Expire(time.Minute); removed != 0 {
		t.Errorf("过期扫描移除了 %d 个节点，手动地址本应保留", removed)
	}
	if n := len(s.Snapshot()); n != 1 {
		t.Error("手动添加的节点不该被过期掉")
	}
}

// TestAddManualIsIdempotent 验证同地址重复手动添加不会产生两条记录。
func TestAddManualIsIdempotent(t *testing.T) {
	s := NewStore()
	s.AddManual("a", "alpha", ep("10.0.0.1:9000"))
	s.AddManual("a", "alpha", ep("10.0.0.1:9000"))

	if p := onlyPeer(t, s); len(p.Endpoints) != 1 {
		t.Errorf("期望 1 个地址，实际 %d 个", len(p.Endpoints))
	}
}

// TestExpireRemovesAnnounceOnlyPeer 验证全靠广播的节点在静默之后消失。
func TestExpireRemovesAnnounceOnlyPeer(t *testing.T) {
	s := NewStore()
	observe(s, "a", "alpha", "10.0.0.1:9000", time.Now().Add(-time.Hour))

	if removed := s.Expire(time.Minute); removed != 1 {
		t.Fatalf("移除了 %d 个节点，期望 1 个", removed)
	}
	if n := len(s.Snapshot()); n != 0 {
		t.Errorf("表里还剩 %d 个节点", n)
	}
}

// TestExpirePrunesStaleEndpointButKeepsPeer 验证只淘汰过期的地址，节点本身还在。
func TestExpirePrunesStaleEndpointButKeepsPeer(t *testing.T) {
	s := NewStore()
	observe(s, "a", "alpha", "10.0.0.1:9000", time.Now().Add(-time.Hour))
	observe(s, "a", "alpha", "192.168.1.7:9000", time.Now())

	if removed := s.Expire(time.Minute); removed != 0 {
		t.Fatalf("移除了 %d 个节点，期望 0 个", removed)
	}

	p := onlyPeer(t, s)
	if len(p.Endpoints) != 1 {
		t.Fatalf("期望只剩 1 个地址，实际 %d 个", len(p.Endpoints))
	}
	if p.Endpoints[0].Addr != "192.168.1.7:9000" {
		t.Errorf("保留的是 %q，期望较新的那个", p.Endpoints[0].Addr)
	}
}

// TestExpireKeepsFreshPeer 验证新鲜节点不受影响。
func TestExpireKeepsFreshPeer(t *testing.T) {
	s := NewStore()
	observe(s, "a", "alpha", "10.0.0.1:9000", time.Now())

	if removed := s.Expire(time.Minute); removed != 0 {
		t.Errorf("移除了 %d 个节点", removed)
	}
	if n := len(s.Snapshot()); n != 1 {
		t.Errorf("表里有 %d 个节点，期望 1 个", n)
	}
}

// TestSnapshotIsDeepCopy 验证修改快照不会影响表内状态。
//
// Endpoints 是切片，只复制结构体会让它和表内共享底层数组——那样调用方一个赋值就
// 能改掉表里的地址，而且属于过很久才暴露的那类问题。
func TestSnapshotIsDeepCopy(t *testing.T) {
	s := NewStore()
	observe(s, "a", "alpha", "10.0.0.1:9000", time.Now())

	snap := s.Snapshot()
	snap[0].Name = "tampered"
	snap[0].Endpoints[0].Addr = "tampered"

	again := onlyPeer(t, s)
	if again.Name == "tampered" {
		t.Error("快照的名字改动影响到了表内状态")
	}
	if again.Endpoints[0].Addr == "tampered" {
		t.Error("快照的地址改动影响到了表内状态")
	}
}

// TestSnapshotSortedByID 验证快照按 ID 升序，界面才不会每秒抖动。
func TestSnapshotSortedByID(t *testing.T) {
	s := NewStore()
	now := time.Now()
	observe(s, "c", "c", "10.0.0.3:9000", now)
	observe(s, "a", "a", "10.0.0.1:9000", now)
	observe(s, "b", "b", "10.0.0.2:9000", now)

	snap := s.Snapshot()
	for i := 1; i < len(snap); i++ {
		if snap[i-1].ID >= snap[i].ID {
			t.Fatalf("没有按 ID 升序：%s 排在 %s 前面", snap[i-1].ID, snap[i].ID)
		}
	}
}

// TestCandidatesPrefersAnnounceThenFreshest 验证拨号优先级。
func TestCandidatesPrefersAnnounceThenFreshest(t *testing.T) {
	s := NewStore()
	now := time.Now()

	s.AddManual("a", "alpha", ep("10.0.0.9:9000"))
	observe(s, "a", "alpha", "10.0.0.1:9000", now.Add(-2*time.Hour))
	observe(s, "a", "alpha", "10.0.0.2:9000", now.Add(-time.Hour))

	got := onlyPeer(t, s).Candidates()
	want := []string{"10.0.0.2:9000", "10.0.0.1:9000", "10.0.0.9:9000"}
	if len(got) != len(want) {
		t.Fatalf("期望 %d 个候选，实际 %d 个：%+v", len(want), len(got), got)
	}
	for i := range want {
		if got[i].Addr != want[i] {
			t.Errorf("第 %d 个候选是 %q，期望 %q", i, got[i].Addr, want[i])
		}
	}
}

// TestPrimaryEmpty 验证没有地址时 Primary 报告失败，而不是返回一个零值地址。
func TestPrimaryEmpty(t *testing.T) {
	var p Peer
	if _, ok := p.Primary(); ok {
		t.Error("没有地址时 Primary 应当返回 false")
	}
}

// TestPrimaryPrefersAnnounce 验证 Primary 取的就是候选里的第一个。
func TestPrimaryPrefersAnnounce(t *testing.T) {
	s := NewStore()
	s.AddManual("a", "alpha", ep("10.0.0.9:9000"))
	observe(s, "a", "alpha", "10.0.0.1:9000", time.Now())

	got, ok := onlyPeer(t, s).Primary()
	if !ok {
		t.Fatal("Primary 应当返回地址")
	}
	if got.Addr != "10.0.0.1:9000" {
		t.Errorf("选中的是 %q，期望广播地址优先", got.Addr)
	}
}

// TestLastSeenReturnsNewest 验证节点的时间戳取所有地址里最新的那个。
func TestLastSeenReturnsNewest(t *testing.T) {
	s := NewStore()
	now := time.Now()
	observe(s, "a", "alpha", "10.0.0.1:9000", now.Add(-2*time.Hour))
	observe(s, "a", "alpha", "10.0.0.2:9000", now)

	if got := onlyPeer(t, s).LastSeen(); !got.Equal(now) {
		t.Errorf("LastSeen = %v，期望 %v", got, now)
	}
}

// TestLastSeenZeroWhenNoEndpoint 验证没有地址时返回零值。
func TestLastSeenZeroWhenNoEndpoint(t *testing.T) {
	var p Peer
	if got := p.LastSeen(); !got.IsZero() {
		t.Errorf("LastSeen = %v，期望零值", got)
	}
}

// TestConcurrentAccess 验证并发写入与读取没有数据竞争，且结果正确。
func TestConcurrentAccess(t *testing.T) {
	const (
		workers   = 8
		perWorker = 50
	)

	s := NewStore()
	done := make(chan struct{})

	go func() {
		for i := 0; i < 200; i++ {
			_ = s.Snapshot()
		}
		close(done)
	}()

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				id := strconv.Itoa(w) + "-" + strconv.Itoa(i)
				s.Observe(Observation{
					ID:   id,
					Name: id,
					Addr: ep("10.0.0.1:9000"),
					At:   time.Now(),
				})
			}
		}(w)
	}
	wg.Wait()
	<-done

	if got, want := len(s.Snapshot()), workers*perWorker; got != want {
		t.Errorf("表里有 %d 个节点，期望 %d 个", got, want)
	}
}

// TestOnlineOnlyCountsAnnounceAddresses 验证在线判据只认广播来源。
//
// 手动地址永不于过期，如果拿「在表里」当在线，手动添加的节点会永远显示在线。
func TestOnlineOnlyCountsAnnounceAddresses(t *testing.T) {
	now := time.Now()
	const timeout = 10 * time.Second

	manual := Endpoint{Endpoint: ep("10.0.0.1:9000"), Source: SourceManual, LastSeen: now}
	if (Peer{ID: "a", Endpoints: []Endpoint{manual}}).Online(now, timeout) {
		t.Error("只有手动地址的节点不该被判为在线")
	}

	fresh := Endpoint{Endpoint: ep("10.0.0.1:9000"), Source: SourceAnnounce, LastSeen: now}
	if !(Peer{ID: "a", Endpoints: []Endpoint{fresh}}).Online(now, timeout) {
		t.Error("刚广播过的节点应当在线")
	}

	stale := Endpoint{Endpoint: ep("10.0.0.1:9000"), Source: SourceAnnounce, LastSeen: now.Add(-time.Minute)}
	if (Peer{ID: "a", Endpoints: []Endpoint{stale}}).Online(now, timeout) {
		t.Error("广播已经过期的节点不该被判为在线")
	}

	// 手动 + 过期广播：仍然离线。
	mixed := Peer{ID: "a", Endpoints: []Endpoint{manual, stale}}
	if mixed.Online(now, timeout) {
		t.Error("手动地址不能把过期的广播地址撑成在线")
	}
}

// TestHasManualCountsOnlyManualAddresses 验证手动来源能被单独认出来。
//
// 界面靠它区分「我登记过、但没听到广播」与「听过、后来静默了」——这两种状态对
// 用户的含义完全不同，前者值得拨一次，后者大概率是对方走了。
func TestHasManualCountsOnlyManualAddresses(t *testing.T) {
	now := time.Now()

	manual := Endpoint{Endpoint: ep("10.0.0.1:9000"), Source: SourceManual, LastSeen: now}
	if !(Peer{ID: "a", Endpoints: []Endpoint{manual}}).HasManual() {
		t.Error("手动地址应当被认出来")
	}

	announced := Endpoint{Endpoint: ep("10.0.0.1:9000"), Source: SourceAnnounce, LastSeen: now}
	if (Peer{ID: "a", Endpoints: []Endpoint{announced}}).HasManual() {
		t.Error("广播地址不该被当成手动地址")
	}

	mixed := Peer{ID: "a", Endpoints: []Endpoint{announced, manual}}
	if !mixed.HasManual() {
		t.Error("同时挂着两种来源时应当认出手动地址")
	}

	if (Peer{ID: "a"}).HasManual() {
		t.Error("没有地址的节点不该报手动")
	}
}
