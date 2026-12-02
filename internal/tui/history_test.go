package tui

import (
	"strings"
	"testing"
	"time"
)

// TestHistorySeededOncePerPeer 验证磁盘历史只灌一次。
//
// refresh 每秒跑一次，没有"灌过了"的标记就会每秒读一遍盘。
func TestHistorySeededOncePerPeer(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))

	calls := 0
	m.deps.History = func(string) []HistoryEntry {
		calls++
		return []HistoryEntry{{At: time.Now(), Body: "旧消息"}}
	}

	m.refresh()
	m.refresh()
	m.refresh()

	if calls != 1 {
		t.Errorf("读了 %d 次盘，期望只读 1 次", calls)
	}
	if got := m.chat[idA]; len(got) != 1 || got[0].body != "旧消息" {
		t.Fatalf("会话里没有补进历史：%+v", got)
	}
	if !strings.Contains(m.View(), "旧消息") {
		t.Error("补进来的历史没有渲染出来")
	}
}

// TestHistoryNotSeededOverLiveMessages 验证已经收到的实时消息优先。
//
// 把旧记录插到实时消息前面会让人以为顺序乱了。
func TestHistoryNotSeededOverLiveMessages(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))
	m.appendChat(idA, chatEntry{at: time.Now(), fromID: idA, body: "实时的"})

	m.deps.History = func(string) []HistoryEntry {
		return []HistoryEntry{{At: time.Now(), Body: "旧的"}}
	}
	m.refresh()

	got := m.chat[idA]
	if len(got) != 1 || got[0].body != "实时的" {
		t.Errorf("会话被历史覆盖了：%+v", got)
	}
}

// TestNoHistoryKeepsConversationEmpty 验证不读历史时行为与不落盘完全一致。
func TestNoHistoryKeepsConversationEmpty(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))
	m.deps.History = nil
	m.refresh()

	if len(m.chat[idA]) != 0 {
		t.Errorf("没有历史来源时不该凭空长出消息：%+v", m.chat[idA])
	}
}
