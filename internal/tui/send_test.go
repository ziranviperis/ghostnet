package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ziranviperis/ghostnet/internal/peer"
)

// TestSendGoesThroughInjectedFunc 验证「回车发送」只经过注入的 Deps.Send。
//
// 这条断言是这次重构的核心：界面一旦自己拨号，这个假函数就不会被调用，
// 测试立刻失败。
func TestSendGoesThroughInjectedFunc(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))

	var gotTo peer.Peer
	var gotBody string
	m.deps.Send = func(to peer.Peer, body string) (peer.Reach, error) {
		gotTo, gotBody = to, body
		return peer.Reach{}, nil
	}

	m.input.SetValue("你好")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)

	if cmd == nil {
		t.Fatal("回车后应当返回一个 tea.Cmd")
	}

	msg, ok := cmd().(sentMsg)
	if !ok {
		t.Fatalf("tea.Cmd 返回的不是 sentMsg")
	}
	if msg.err != nil {
		t.Fatalf("发送失败：%v", msg.err)
	}
	if gotTo.ID != idA {
		t.Errorf("投给 %q，期望 %q", gotTo.ID, idA)
	}
	if gotBody != "你好" {
		t.Errorf("正文是 %q，期望 %q", gotBody, "你好")
	}

	// 结果回投之后应当记录一条自己发出的消息。
	next, _ := m.Update(msg)
	m = next.(Model)
	entries := m.chat[idA]
	if len(entries) != 1 || !entries[0].self || entries[0].body != "你好" {
		t.Errorf("会话记录不对：%+v", entries)
	}
	if m.status != "已发送" {
		t.Errorf("状态栏是 %q，期望 %q", m.status, "已发送")
	}
}

// TestSendFailureBecomesStatusLine 验证发送失败不是静默的：状态栏报错，
// 会话里留下一行失败标记。
func TestSendFailureBecomesStatusLine(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))
	m.deps.Send = func(peer.Peer, string) (peer.Reach, error) {
		return peer.Reach{}, errors.New("连不上 172.16.181.165:9101（connection refused）")
	}

	m.input.SetValue("hi")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	if cmd == nil {
		t.Fatal("回车后应当返回一个 tea.Cmd")
	}

	next, _ := m.Update(cmd())
	m = next.(Model)

	if !strings.Contains(m.status, "发送失败") {
		t.Errorf("状态栏是 %q，应当包含发送失败", m.status)
	}
	if m.statusKind != statusErr {
		t.Errorf("状态类型是 %v，期望 statusErr", m.statusKind)
	}
	entries := m.chat[idA]
	if len(entries) != 1 || !entries[0].failure {
		t.Errorf("会话里应当留下一条失败标记：%+v", entries)
	}
}

// TestSendWithoutInjectedFuncFailsSafely 验证漏设 Deps.Send 时不会 panic。
//
// New 会把缺失的 Send 兜底成返回错误的实现。没有这层兜底，按下回车就是一次
// nil 调用，而它发生在 tea.Cmd 的 goroutine 里——panic 会带掉整个进程，堆栈里
// 还看不出是哪个依赖没配。
func TestSendWithoutInjectedFuncFailsSafely(t *testing.T) {
	// testModel 不设置 Send，正好就是漏配的情形。
	m := testModel(100, 30, samplePeer(idA, "alpha"))
	m.input.SetValue("hi")

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	if cmd == nil {
		t.Fatal("回车后应当返回一个 tea.Cmd")
	}

	// 这行在没有兜底时会 panic，而不是返回失败。
	next, _ := m.Update(cmd())
	m = next.(Model)

	if !strings.Contains(m.status, "发送失败") {
		t.Errorf("状态栏是 %q，应当包含发送失败", m.status)
	}
	if m.statusKind != statusErr {
		t.Errorf("状态类型是 %v，期望 statusErr", m.statusKind)
	}
}
