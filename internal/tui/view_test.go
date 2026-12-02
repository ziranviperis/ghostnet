package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/transport"
)

// testModel 构造一个尺寸已设定、节点表已填好的界面，便于不依赖终端做渲染测试。
func testModel(w, h int, peers ...peer.Peer) Model {
	store := peer.NewStore()
	for _, p := range peers {
		observePeer(store, p)
	}

	m := New(Deps{
		SelfID:   strings.Repeat("0", 32),
		SelfName: "tester",
		Port:     9101,
		Store:    store,
	})
	m.width, m.height = w, h
	m.input.Width = w - 4
	m.refresh()
	return m
}

// observePeer 把 samplePeer 造出来的节点当作"刚被广播听到"灌进表里。
func observePeer(store *peer.Store, p peer.Peer) {
	for _, ep := range p.Endpoints {
		store.Observe(peer.Observation{ID: p.ID, Name: p.Name, Addr: ep.Endpoint, At: ep.LastSeen})
	}
}

func samplePeer(id, name string) peer.Peer {
	return peer.Peer{
		ID:   id,
		Name: name,
		Endpoints: []peer.Endpoint{{
			Endpoint: transport.Endpoint{Network: transport.NetworkTCP, Addr: "172.16.181.165:9101"},
			Source:   peer.SourceAnnounce,
			LastSeen: time.Now(),
		}},
	}
}

const (
	idA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	idB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// TestBodySeparatorSpansFullHeight 验证左右两栏之间的竖线贯穿整个正文区。
//
// lipgloss.JoinHorizontal 对较矮的块是用空行补齐的，所以竖线不会自己长高——
// 传一行 "│" 进去只会出现在第一行，其余全是空白。
func TestBodySeparatorSpansFullHeight(t *testing.T) {
	m := testModel(100, 24, samplePeer(idA, "alpha"))
	lines := strings.Split(m.View(), "\n")

	// 第 0 行是顶栏，正文从第 1 行开始。
	for i := 1; i <= m.bodyHeight(); i++ {
		if i >= len(lines) {
			break
		}
		if !strings.Contains(lines[i], "│") {
			t.Errorf("第 %d 行缺少左右分隔线：%q", i, lines[i])
		}
	}
}

// TestViewFillsExactlyTheTerminal 验证渲染结果的行数与宽度都不越界。
//
// 多一行会让全屏界面整体上滚，看起来像画面在抖；宽一行会让终端强制折行，
// 同样破版。这是不看屏幕也能自动化检查的最关键一条。
func TestViewFillsExactlyTheTerminal(t *testing.T) {
	sizes := [][2]int{{80, 24}, {60, 20}, {40, 12}, {120, 40}, {200, 50}}
	for _, size := range sizes {
		m := testModel(size[0], size[1],
			samplePeer(idA, "alpha"),
			samplePeer(idB, "beta"),
		)

		lines := strings.Split(m.View(), "\n")
		if len(lines) != size[1] {
			t.Errorf("%dx%d: 渲染 %d 行，期望 %d 行", size[0], size[1], len(lines), size[1])
		}

		for i, l := range lines {
			if w := lipgloss.Width(l); w > size[0] {
				t.Errorf("%dx%d: 第 %d 行宽 %d，超出终端宽度 %d（%q）", size[0], size[1], i, w, size[0], l)
			}
		}
	}
}

// TestViewShowsNodesAndStatus 验证节点进了列表，且在线状态与选中标记都出现了。
func TestViewShowsNodesAndStatus(t *testing.T) {
	m := testModel(100, 30,
		samplePeer(idA, "alpha"),
		samplePeer(idB, "beta"),
	)

	out := m.View()
	for _, want := range []string{"GHOSTNET", "CONNECTED", "NODES", "alpha", "beta", "ONLINE", "▌"} {
		if !strings.Contains(out, want) {
			t.Errorf("View() 里找不到 %q", want)
		}
	}
}

// TestViewRendersMessagesWithTimeAndSender 验证消息带上了时间戳与发送者。
func TestViewRendersMessagesWithTimeAndSender(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))

	updated, _ := m.Update(IncomingMsg{FromID: idA, Body: "你好"})
	m = updated.(Model)

	out := m.View()
	if !strings.Contains(out, "你好") {
		t.Error("消息正文没有渲染出来")
	}
	// 有名字时发送者显示名字（大写风格），没有名字才退回短 ID。
	if !strings.Contains(out, "ALPHA") {
		t.Errorf("发送者名字没有渲染出来，输出：\n%s", out)
	}
	if !strings.Contains(out, ":") {
		t.Error("时间戳没有渲染出来")
	}
}

// TestUnreadCountsForUnselectedPeer 验证收到非当前会话的消息会计入未读。
func TestUnreadCountsForUnselectedPeer(t *testing.T) {
	m := testModel(100, 30,
		samplePeer(idA, "alpha"),
		samplePeer(idB, "beta"),
	)
	// 默认选中排序后的第一个（alpha）。
	if m.nodes[m.sel].peer.ID != idA {
		t.Fatalf("默认选中的是 %q，期望 alpha", m.nodes[m.sel].peer.ID)
	}

	updated, _ := m.Update(IncomingMsg{FromID: idB, Body: "在吗"})
	m = updated.(Model)

	if got := m.unread[idB]; got != 1 {
		t.Errorf("未读 = %d，期望 1", got)
	}
	if got := m.unread[idA]; got != 0 {
		t.Errorf("当前会话不该有未读，实际 %d", got)
	}

	// 切到 beta 之后未读应当清零。
	m.moveSelection(1)
	if got := m.unread[idB]; got != 0 {
		t.Errorf("选中后未读 = %d，期望 0", got)
	}
}

// TestSelectionFollowsPeerID 验证节点表重排时选中的仍是同一个节点，而不是同一个下标。
func TestSelectionFollowsPeerID(t *testing.T) {
	m := testModel(100, 30,
		samplePeer(idB, "beta"),
		samplePeer("cccccccccccccccccccccccccccccccc", "gamma"),
	)
	if m.nodes[m.sel].peer.ID != idB {
		t.Fatalf("初始选中的是 %q，期望 beta", m.nodes[m.sel].peer.ID)
	}

	// 插入一个按名字排在 beta 之前的节点：beta 的下标会从 0 变 1。
	next := peer.NewStore()
	for _, n := range m.nodes {
		observePeer(next, n.peer)
	}
	observePeer(next, samplePeer(idA, "aaa"))
	m.deps.Store = next
	m.refresh()

	if m.nodes[m.sel].peer.ID != idB {
		t.Errorf("选中的是 %q，期望仍是 beta（选中项应当跟着 ID 走）", m.nodes[m.sel].peer.ID)
	}
	if m.sel == 0 {
		t.Error("beta 的下标本应改变，列表排序可能没生效")
	}
}

// TestOfflinePeerStaysVisible 验证掉线的节点不会直接从列表里消失。
//
// peer.Store 只存当前在线的节点，掉线即删除。如果界面也照搬，用户会看到
// 联系人凭空蒸发——所以界面自己记着"见过谁"，把掉线的标成 OFFLINE。
func TestOfflinePeerStaysVisible(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"), samplePeer(idB, "beta"))

	next := peer.NewStore()
	observePeer(next, samplePeer(idA, "alpha"))
	m.deps.Store = next
	m.refresh()

	var beta *node
	for i := range m.nodes {
		if m.nodes[i].peer.ID == idB {
			beta = &m.nodes[i]
		}
	}
	if beta == nil {
		t.Fatal("beta 从列表里消失了，应当作为离线节点保留")
	}
	if beta.online {
		t.Error("beta 应为离线状态")
	}
	if !strings.Contains(m.View(), "OFFLINE") {
		t.Error("界面上没有显示 OFFLINE")
	}
}

// TestChatScrollAnchorSurvivesNewMessages 验证翻历史时新消息不会把视图拽回底部。
func TestChatScrollAnchorSurvivesNewMessages(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))

	for i := 0; i < 20; i++ {
		updated, _ := m.Update(IncomingMsg{FromID: idA, Body: "消息"})
		m = updated.(Model)
	}

	m.scrollChat(-1)
	if m.chatTop < 0 {
		t.Fatal("向上翻之后锚点应当固定成一个下标")
	}
	anchor := m.chatTop

	updated, _ := m.Update(IncomingMsg{FromID: idA, Body: "新消息"})
	m = updated.(Model)

	if m.chatTop != anchor {
		t.Errorf("锚点从 %d 变成了 %d，新消息不该打断浏览位置", anchor, m.chatTop)
	}
}

// TestChatWrapsLongAndMultilineMessages 验证长消息与多行消息都被正确处理。
func TestChatWrapsLongAndMultilineMessages(t *testing.T) {
	m := testModel(60, 24, samplePeer(idA, "alpha"))

	long := strings.Repeat("很长的中文消息", 12)
	updated, _ := m.Update(IncomingMsg{FromID: idA, Body: long + "\n第二行"})
	m = updated.(Model)

	lines := strings.Split(m.View(), "\n")
	if len(lines) != 24 {
		t.Fatalf("渲染 %d 行，期望 24 行", len(lines))
	}
	for i, l := range lines {
		if w := lipgloss.Width(l); w > 60 {
			t.Errorf("第 %d 行宽 %d，超出终端宽度：%q", i, w, l)
		}
	}
}

// manualModel 构造一个"只通过 /connect 登记过、从没听到过广播"的节点。
//
// 与 testModel 的唯一区别就在这里：那条走 Observe（广播来源），这条走 AddManual。
func manualModel(id, name, addr string) Model {
	store := peer.NewStore()
	store.AddManual(id, name, transport.Endpoint{Network: transport.NetworkTCP, Addr: addr})

	m := New(Deps{
		SelfID:   strings.Repeat("0", 32),
		SelfName: "tester",
		Port:     9101,
		Store:    store,
	})
	m.width, m.height = 100, 30
	m.input.Width = 96
	m.refresh()
	return m
}

// TestManualPeerCardSaysManual 验证手动登记的节点不被打上 OFFLINE。
//
// 这就是三态存在的理由：/connect 明明连上了，卡片却写 OFFLINE，用户只能以为自己
// 没连上——之前他来问「显示对方不在线」就是这一行字。
func TestManualPeerCardSaysManual(t *testing.T) {
	m := manualModel(idA, "bob", "172.16.181.28:9000")
	view := m.View()

	if !strings.Contains(view, "MANUAL") {
		t.Error("手动登记的节点应当在卡片上标 MANUAL")
	}
	if strings.Contains(view, "OFFLINE") {
		t.Error("手动登记的节点不该被标成 OFFLINE")
	}
}
