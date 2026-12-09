package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ziranviperis/ghostnet/internal/peer"
)

// TestConnectCommandGoesThroughInjectedFunc 验证 /connect 只经过注入的 Deps.Connect。
//
// 和发送一样，连上某个地址是网络层的事：界面一旦自己拨号，这个假函数就不会被调用，
// 测试立刻失败。
func TestConnectCommandGoesThroughInjectedFunc(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))

	var gotAddr string
	// 真实的 Connect 会把对端登记进节点表；夹具也要照做，否则界面刷新时看不到它。
	store := m.deps.Store
	m.deps.Connect = func(addr string) (peer.Peer, error) {
		gotAddr = addr
		p := samplePeer(idB, "beta")
		store.AddManual(p.ID, p.Name, p.Endpoints[0].Endpoint)
		return p, nil
	}

	m.input.SetValue("/connect 10.0.0.1:9201")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)

	if cmd == nil {
		t.Fatal("回车后应当返回一个 tea.Cmd")
	}

	msg, ok := cmd().(connectedMsg)
	if !ok {
		t.Fatalf("tea.Cmd 返回的不是 connectedMsg")
	}
	if gotAddr != "10.0.0.1:9201" {
		t.Errorf("连接的是 %q，期望 10.0.0.1:9201", gotAddr)
	}
	if msg.err != nil {
		t.Fatalf("连接失败：%v", msg.err)
	}

	// 结果回投之后：新节点出现在列表里并被选中，状态栏给出确认。
	probed := false
	m.deps.Probe = func(peer.Peer) error { probed = true; return nil }

	next, cmd := m.Update(msg)
	m = next.(Model)

	if m.status != "已连接 beta" {
		t.Errorf("状态栏是 %q，期望「已连接 beta」", m.status)
	}
	if cur, ok := m.selected(); !ok || cur.peer.ID != idB {
		t.Errorf("选中项没有切到新连上的节点")
	}
	// 只手动登记过、还没说过话：它在列表里，但"最近说过话"必须是空的。
	// 连接成功不等于聊过天，把连接时刻写成说活时间会让排在它前面的节点莫名下沉。
	if cur, _ := m.selected(); !cur.peer.LastSpoke.IsZero() {
		t.Error("一次手动连接不该被记成说过话")
	}
	// 连接成功本身就是"对面确实在那儿"，顺手问一句让卡片上的词有依据。
	if cmd != nil {
		cmd()
	}
	if !probed {
		t.Error("连接成功后应当顺手询问一次")
	}
}

// TestConnectCommandWithoutAddress 验证只敲 /connect 时给出用法提示，不发请求。
func TestConnectCommandWithoutAddress(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))

	called := false
	m.deps.Connect = func(string) (peer.Peer, error) {
		called = true
		return peer.Peer{}, nil
	}

	m.input.SetValue("/connect")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)

	if cmd != nil {
		t.Error("缺地址时不该发起连接")
	}
	if called {
		t.Error("缺地址时注入的连接函数不该被调用")
	}
	if !strings.Contains(m.status, "用法") {
		t.Errorf("状态栏是 %q，应当给出用法", m.status)
	}
}

// TestConnectFailureBecomesStatusLine 验证连接失败不是静默的。
func TestConnectFailureBecomesStatusLine(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))
	m.deps.Connect = func(string) (peer.Peer, error) {
		return peer.Peer{}, errors.New("连不上 10.0.0.1:9201（connection refused）")
	}

	m.input.SetValue("/connect 10.0.0.1:9201")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)

	next, _ := m.Update(cmd())
	m = next.(Model)

	if !strings.Contains(m.status, "连接失败") {
		t.Errorf("状态栏是 %q，应当包含连接失败", m.status)
	}
	if m.statusKind != statusErr {
		t.Errorf("状态类型是 %v，期望 statusErr", m.statusKind)
	}
}

// TestUnknownCommand 验证不认识的斜杠命令被明确拒绝，而不是当成消息发出去。
func TestUnknownCommand(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))

	sent := false
	m.deps.Send = func(peer.Peer, string) (peer.Reach, peer.Failure, error) {
		sent = true
		return peer.Reach{}, peer.FailureNone, nil
	}

	m.input.SetValue("/whatever")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)

	if cmd != nil {
		t.Error("未知命令不该产生 tea.Cmd")
	}
	if sent {
		t.Error("未知命令不该被当成消息发出去")
	}
	if !strings.Contains(m.status, "未知命令") {
		t.Errorf("状态栏是 %q，应当提示未知命令", m.status)
	}
}
