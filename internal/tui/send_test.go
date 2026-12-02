package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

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

// TestSendReachesManualPeer 钉住手动连接的节点发得出去。
//
// 在线判据只看组播广播（peer.Peer.Online），手动地址永远不会让它变绿；早先发送前
// 只挡一道「不在线」，于是 /connect 的路整个被堵死——而手动连接恰恰是组播失效时
// 唯一的通路，等于把兜底方案废掉了。
func TestSendReachesManualPeer(t *testing.T) {
	m := manualModel(idA, "bob", "172.16.181.28:9000")
	if len(m.nodes) != 1 {
		t.Fatalf("节点数 = %d，期望 1", len(m.nodes))
	}
	if m.nodes[0].online {
		t.Fatal("手动登记不该被判为在线（判据只看广播）")
	}

	var gotTo peer.Peer
	m.deps.Send = func(to peer.Peer, body string) (peer.Reach, error) {
		gotTo = to
		return peer.Reach{}, nil
	}

	m.input.SetValue("你好")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)

	if cmd == nil {
		t.Fatalf("回车后应当返回 tea.Cmd，状态栏却是 %q", m.status)
	}
	msg, ok := cmd().(sentMsg)
	if !ok || msg.err != nil {
		t.Fatalf("发送结果不对：%+v", msg)
	}
	if gotTo.ID != idA {
		t.Errorf("投给 %q，期望 %q", gotTo.ID, idA)
	}
}

// TestSendStillBlocksPeerThatWentSilent 验证「听过、后来静默」的节点仍然被立刻挡回。
//
// 给手动地址破例，不代表广播来源的也要放行：那种节点是真走了，拨过去只会白等三秒，
// 不如马上说清楚。
func TestSendStillBlocksPeerThatWentSilent(t *testing.T) {
	p := samplePeer(idA, "alpha")
	p.Endpoints[0].LastSeen = time.Now().Add(-time.Minute) // 静默一分钟，早过了 10 秒超时
	m := testModel(100, 30, p)

	sent := false
	m.deps.Send = func(peer.Peer, string) (peer.Reach, error) {
		sent = true
		return peer.Reach{}, nil
	}

	m.input.SetValue("你好")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)

	if cmd != nil || sent {
		t.Error("静默的广播节点不该被拨号")
	}
	if !strings.Contains(m.status, "不在线") {
		t.Errorf("状态栏是 %q，应当提示不在线", m.status)
	}
}

// TestTypingReachesInputFromTheStart 验证启动后不用先按 Tab 就能直接打字。
//
// textinput.Model.Update 的第一行是"没有焦点就直接返回"，而界面自己的 focus 字段
// 是 focusInput——看起来一切正常，只有真敲字才会发现没反应。少了 New 里那次显式
// Focus，症状是"敲什么都没反应，Tab 一圈回来就好了"，很难联想到初始焦点。
func TestTypingReachesInputFromTheStart(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("h")})
	m = updated.(Model)

	if got := m.input.Value(); got != "h" {
		t.Errorf("输入框里是 %q，期望 h（启动后应当可以直接打字）", got)
	}
}
