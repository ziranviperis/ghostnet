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
	m.deps.Send = func(to peer.Peer, body string) (peer.Reach, peer.Failure, error) {
		gotTo, gotBody = to, body
		return peer.Reach{}, peer.FailureNone, nil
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
// 会话里留下一行失败标记，没发出去的正文回到输入框。
func TestSendFailureBecomesStatusLine(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))
	m.deps.Send = func(peer.Peer, string) (peer.Reach, peer.Failure, error) {
		return peer.Reach{}, peer.FailureUnreachable,
			errors.New("连不上 172.16.181.165:9101（connection refused）")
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
		t.Fatalf("会话里应当留下一条失败标记：%+v", entries)
	}
	if entries[0].failureKind != peer.FailureUnreachable {
		t.Errorf("失败归类是 %v，期望 unreachable", entries[0].failureKind)
	}
	// 原文必须留着：失败的是"这一句没送出去"，不是"刚才没写过东西"。
	if entries[0].body != "hi" {
		t.Errorf("失败行里的正文是 %q，期望原文 hi", entries[0].body)
	}
	// 正文回到输入框，用户不用重打一遍。
	if got := m.input.Value(); got != "hi" {
		t.Errorf("输入框是 %q，期望正文被放回去", got)
	}
	if !m.fail[idA] {
		t.Error("列表上应当把这个节点标成发送失败")
	}
}

// TestSendSuccessClearsFailureMark 验证失败标记会被下一次成功撤掉。
func TestSendSuccessClearsFailureMark(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))

	fail := true
	m.deps.Send = func(peer.Peer, string) (peer.Reach, peer.Failure, error) {
		if fail {
			return peer.Reach{}, peer.FailureUnreachable, errors.New("连不上")
		}
		return peer.Reach{}, peer.FailureNone, nil
	}

	m.input.SetValue("hi")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	next, _ := m.Update(cmd())
	m = next.(Model)
	if !m.fail[idA] {
		t.Fatal("第一次失败应当留下标记")
	}

	fail = false
	m.input.SetValue("hi again")
	updated, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	next, _ = m.Update(cmd())
	m = next.(Model)

	if m.fail[idA] {
		t.Error("发送成功之后标记应当被撤掉")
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
// 手动地址是组播失效时唯一的通路，而"它有没有在广播"这件事对这条通路毫无意义。
// 早先发送前挡过一道「不在线」，把 /connect 连上的对端整个堵死，等于把兜底方案
// 废掉了；现在发送前不做任何本地判断，能不能送到由拨号结果说了算。
func TestSendReachesManualPeer(t *testing.T) {
	m := manualModel(idA, "bob", "172.16.181.28:9000")
	if len(m.nodes) != 1 {
		t.Fatalf("节点数 = %d，期望 1", len(m.nodes))
	}

	var gotTo peer.Peer
	m.deps.Send = func(to peer.Peer, body string) (peer.Reach, peer.Failure, error) {
		gotTo = to
		return peer.Reach{}, peer.FailureNone, nil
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

// TestSendAttemptsPeerThatWentSilent 验证「听过、后来静默」的节点仍然会被拨一次。
//
// 界面不再自己判断谁能连上：那种判断要么靠广播（组播坏了就全错），要么靠上一次
// 的经验（对端刚恢复时正好错）。拨一次三秒钟就能得到真答案，失败了还有红色的
// 失败标记把话说清楚，比事先猜一个"它不在了"更诚实。
func TestSendAttemptsPeerThatWentSilent(t *testing.T) {
	p := samplePeer(idA, "alpha")
	p.Endpoints[0].LastSeen = time.Now().Add(-time.Minute) // 静默一分钟，早过了 10 秒超时
	m := testModel(100, 30, p)

	sent := false
	m.deps.Send = func(peer.Peer, string) (peer.Reach, peer.Failure, error) {
		sent = true
		return peer.Reach{}, peer.FailureUnreachable, errors.New("连不上")
	}

	m.input.SetValue("你好")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)

	if cmd == nil {
		t.Fatalf("静默的节点也应当拨一次，状态栏却是 %q", m.status)
	}
	if _, ok := cmd().(sentMsg); !ok {
		t.Fatal("tea.Cmd 返回的不是 sentMsg")
	}
	if !sent {
		t.Error("注入的 Send 没有被调用")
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
