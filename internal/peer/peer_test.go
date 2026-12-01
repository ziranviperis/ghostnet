package peer

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// TestUpsertInserts 验证插入后 Snapshot 恰好 1 条，且内容一致。
func TestUpsertInserts(t *testing.T) {
	s := NewStore()
	p := Peer{ID: "a", Name: "node-a", Addr: "10.0.0.1:9000", LastSeen: time.Now()}
	s.Upsert(p)

	got := s.Snapshot()
	if len(got) != 1 {
		t.Fatalf("len(Snapshot) = %d, want 1", len(got))
	}
	if got[0].ID != p.ID || got[0].Name != p.Name || got[0].Addr != p.Addr {
		t.Errorf("got %+v, want %+v", got[0], p)
	}
}

// TestUpsertReplacesSameID 验证同 ID 写两次仍只 1 条，字段为新值（整条覆盖语义）。
func TestUpsertReplacesSameID(t *testing.T) {
	s := NewStore()
	s.Upsert(Peer{ID: "a", Name: "old", Addr: "10.0.0.1:1", LastSeen: time.Now()})
	s.Upsert(Peer{ID: "a", Name: "new", Addr: "10.0.0.2:2", LastSeen: time.Now()})

	got := s.Snapshot()
	if len(got) != 1 {
		t.Fatalf("len(Snapshot) = %d, want 1", len(got))
	}
	if got[0].Name != "new" || got[0].Addr != "10.0.0.2:2" {
		t.Errorf("got %+v, want Name=new Addr=10.0.0.2:2", got[0])
	}
}

// TestSnapshotIsIndependent 验证修改返回值（改字段、append）不会反向影响 Store 内部。
// 顺带验证返回结果按 ID 升序，因为 Snapshot 的实现里包含排序。
func TestSnapshotIsIndependent(t *testing.T) {
	s := NewStore()
	// 用乱序插入，顺便验证排序
	s.Upsert(Peer{ID: "c", Name: "orig-c", LastSeen: time.Now()})
	s.Upsert(Peer{ID: "a", Name: "orig-a", LastSeen: time.Now()})
	s.Upsert(Peer{ID: "b", Name: "orig-b", LastSeen: time.Now()})

	snap := s.Snapshot()
	if len(snap) != 3 {
		t.Fatalf("len = %d, want 3", len(snap))
	}
	if snap[0].ID != "a" || snap[1].ID != "b" || snap[2].ID != "c" {
		t.Errorf("not sorted: %v", []string{snap[0].ID, snap[1].ID, snap[2].ID})
	}

	// 修改返回切片：改元素字段、append，都不该影响内部
	snap[0].Name = "mutated"
	snap = append(snap, Peer{ID: "d"})

	again := s.Snapshot()
	if len(again) != 3 {
		t.Fatalf("len after mutation = %d, want 3", len(again))
	}
	if again[0].Name != "orig-a" {
		t.Errorf("Store was mutated through Snapshot: Name = %q, want %q", again[0].Name, "orig-a")
	}
}

// TestExpireRemovesStale 验证 LastSeen 在 timeout 之外的节点被删，返回删除数量。
func TestExpireRemovesStale(t *testing.T) {
	s := NewStore()
	s.Upsert(Peer{ID: "old", LastSeen: time.Now().Add(-time.Hour)})
	s.Upsert(Peer{ID: "fresh", LastSeen: time.Now()})

	if removed := s.Expire(time.Minute); removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}

	got := s.Snapshot()
	if len(got) != 1 || got[0].ID != "fresh" {
		t.Errorf("remaining = %+v, want [fresh]", got)
	}
}

// TestExpireKeepsFresh 验证刚写入的节点不会被误删（正常边界）。
func TestExpireKeepsFresh(t *testing.T) {
	s := NewStore()
	s.Upsert(Peer{ID: "a", LastSeen: time.Now()})

	if removed := s.Expire(time.Minute); removed != 0 {
		t.Fatalf("removed = %d, want 0", removed)
	}
	if n := len(s.Snapshot()); n != 1 {
		t.Errorf("fresh peer should not be expired, len = %d", n)
	}
}

// TestConcurrentAccess 验证多 goroutine 并发 Upsert + Snapshot 无数据竞争且结果正确。
// 请用 `go test -race` 运行，否则无法发现竞争。
func TestConcurrentAccess(t *testing.T) {
	s := NewStore()

	const workers = 10
	const perWorker = 100

	var wg sync.WaitGroup
	wg.Add(workers * 2)

	// 写者：每个 goroutine 插入 perWorker 个互不相同的 ID
	for w := 0; w < workers; w++ {
		w := w
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				id := fmt.Sprintf("w%d-%03d", w, i)
				s.Upsert(Peer{ID: id, Name: id, LastSeen: time.Now()})
			}
		}()
	}

	// 读者：不断 Snapshot，触发对读锁的压力
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				_ = s.Snapshot()
			}
		}()
	}

	wg.Wait()

	if got := len(s.Snapshot()); got != workers*perWorker {
		t.Errorf("len(Snapshot) = %d, want %d", got, workers*perWorker)
	}
}
