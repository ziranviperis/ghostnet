package main

import (
	"testing"

	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/persist"
)

const testPeerID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// TestHistoryLoaderRoundTrip 验证写下去的能原样读回，方向不丢。
func TestHistoryLoaderRoundTrip(t *testing.T) {
	dir, err := persist.Open(t.TempDir())
	if err != nil {
		t.Fatalf("persist.Open: %v", err)
	}
	h := &historyStore{dir: dir}

	h.appendInbound(testPeerID, "收到的")
	h.appendOutbound(testPeerID, "发出的")

	got := historyLoader(h)(testPeerID)
	if len(got) != 2 {
		t.Fatalf("读回 %d 条，期望 2 条", len(got))
	}
	if got[0].Body != "收到的" || got[0].Self {
		t.Errorf("第一条是 %+v", got[0])
	}
	if got[1].Body != "发出的" || !got[1].Self {
		t.Errorf("第二条是 %+v", got[1])
	}
}

// TestHistoryLoaderNilWhenDisabled 验证关闭时不返回读盘函数。
func TestHistoryLoaderNilWhenDisabled(t *testing.T) {
	if historyLoader(nil) != nil {
		t.Error("未启用时应当返回 nil，界面据此完全不读盘")
	}
}

// TestOpenHistoryRespectsNoHistory 验证 --no-history 不会创建任何目录。
func TestOpenHistoryRespectsNoHistory(t *testing.T) {
	if h := openHistory(true, peer.NewStore()); h != nil {
		t.Error("--no-history 时应当返回 nil")
	}
}

// TestAppendWithBadPeerIDDoesNotPanic 验证非法 ID 只记日志，不影响收发。
//
// 落盘出问题绝不该变成消息发不出去。
func TestAppendWithBadPeerIDDoesNotPanic(t *testing.T) {
	dir, err := persist.Open(t.TempDir())
	if err != nil {
		t.Fatalf("persist.Open: %v", err)
	}
	h := &historyStore{dir: dir}

	h.appendInbound("../../etc/passwd", "不该落盘")
	h.appendOutbound("short", "也不该")
}
