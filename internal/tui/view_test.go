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
// 传一行 "|" 进去只会出现在第一行，其余全是空白。
func TestBodySeparatorSpansFullHeight(t *testing.T) {
	m := testModel(100, 24, samplePeer(idA, "alpha"))
	lines := strings.Split(m.View(), "\n")

	// 顶栏占了 headerRows 行，正文从它下面一行开始。
	for i := headerRows; i < headerRows+m.bodyHeight(); i++ {
		if i >= len(lines) {
			break
		}
		// 分隔线在中列。判断它是否贯穿，比"这一行里出现过 |"更严：后者对一行
		// 只有左栏竖线的情况也会通过。
		if got := runeAtColumn(lines[i], m.peerPaneWidth()); got != "|" {
			t.Errorf("第 %d 行的第 %d 列是 %q，期望分隔线 |：%q", i, m.peerPaneWidth(), got, lines[i])
		}
	}
}

// runeAtColumn 返回显示列 col 上的那个字符（按宽度而不是 rune 下标数格子）。
//
// 汉字占两列，用下标数会从第一个汉字起就全错位。
func runeAtColumn(s string, col int) string {
	cur := 0
	for _, r := range s {
		if cur == col {
			return string(r)
		}
		w := lipgloss.Width(string(r))
		if cur+w > col {
			return "" // col 落在宽字符的中间
		}
		cur += w
	}
	return ""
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

// ambiguousRunes 是「宽度不确定」的常见字符。
//
// 它们在有的终端里占一格、有的占两格（取决于字体和 locale），而本界面每一行都是按
// lipgloss 算出的宽度补空格铺满的——宽度一错就整行错位。ASCII 和汉字没有这个问题，
// 所以界面里只许用这两类。
const ambiguousRunes = "◆◇◈●○◎■□▲△▼▽★☆▁▂▃▄▅▆▇█▌▐░▒▓" +
	"─━│┃┌┐└┘├┤┬┴┼═║╔╗╚╝╠╣╦╩╬" +
	"›‹»«·…×÷±°↑↓←→↔↕†‡§¶°"

// TestViewHasNoAmbiguousWidthRunes 验证界面里没有不确定宽度的字符。
//
// 这条测试守的是 view.go 顶部那条规矩：看不见屏幕时它是唯一的自动化保障。
func TestViewHasNoAmbiguousWidthRunes(t *testing.T) {
	// 尽量把每种元素都画出来：长名字（触发截断）、未读、探测结果、失败的会话。
	m := testModel(60, 20,
		samplePeer(idA, strings.Repeat("很长的名字", 8)),
		samplePeer(idB, "bob"),
	)
	m.unread[idB] = 3
	m.probes[idA] = probeState{at: time.Now(), ok: true}
	m.probes[idB] = probeState{at: time.Now().Add(-2 * time.Hour)}
	m.fail[idA] = true
	m.appendChat(idA, chatEntry{at: time.Now(), fromID: idA, body: "在吗"})
	m.appendChat(idA, chatEntry{
		at: time.Now(), body: "没发出去", failure: true,
		failureKind: peer.FailureAuth, errText: "认证失败",
	})
	m.setStatus("发送失败 - 身份对不上", statusErr)
	m.refresh()

	for _, r := range m.View() {
		if strings.ContainsRune(ambiguousRunes, r) {
			t.Errorf("界面里出现了不确定宽度的字符 %q，它会让整行的宽度算错", r)
		}
	}
}

func TestViewShowsNodesAndStatus(t *testing.T) {
	m := testModel(100, 30,
		samplePeer(idA, "alpha"),
		samplePeer(idB, "beta"),
	)

	out := m.View()
	for _, want := range []string{"GHOSTNET", "CONNECTED", "NODES", "alpha", "beta", "从未", "> "} {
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

// TestFailureRowKeepsBodyAndMarksIt 验证没送出去的消息保留原文、打上 ! 标记，
// 并且给出"为什么"。
//
// 原文必须留着：失败的是"这一句没送出去"，不是"刚才没写过东西"。把正文换成一句
// "发送失败"等于让用户重想一遍。
func TestFailureRowKeepsBodyAndMarksIt(t *testing.T) {
	m := testModel(120, 30, samplePeer(idA, "alpha"))
	m.appendChat(idA, chatEntry{
		at:          time.Now(),
		body:        "在吗",
		failure:     true,
		failureKind: peer.FailureUnreachable,
		errText:     "连不上 172.16.181.28:9101（i/o timeout）",
	})

	out := m.View()
	for _, want := range []string{"在吗", "!", "连不上"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里应当出现 %q，实际：\n%s", want, out)
		}
	}
	// 连不上这类是灰的、会自己好的，不需要把底层错误也摊在会话里。
	if strings.Contains(out, "i/o timeout") {
		t.Error("普通的连不上不该把底层错误也铺进会话")
	}
}

// TestAuthFailureExplainsItself 验证认证失败把原因说清楚，并附上原始错误。
//
// 这一类不是"暂时连不上"，而是"对面可能根本不是你以为的那个人"。它值得多占两行，
// 因为用户唯一需要做的事就是别再把消息发过去。
func TestAuthFailureExplainsItself(t *testing.T) {
	m := testModel(140, 30, samplePeer(idA, "alpha"))
	m.appendChat(idA, chatEntry{
		at:          time.Now(),
		body:        "在吗",
		failure:     true,
		failureKind: peer.FailureAuth,
		errText:     "与 172.16.181.28:9101 认证失败（签名不符）",
	})

	out := m.View()
	for _, want := range []string{"在吗", "身份对不上", "PeerID", "签名不符"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里应当出现 %q，实际：\n%s", want, out)
		}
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

// TestPeerStaysVisibleAfterItGoesQuiet 验证掉出节点表的节点不会从列表里消失。
//
// peer.Store 只存"最近还在广播"的节点，静默即删除。如果界面也照搬，用户会看到
// 联系人凭空蒸发——所以界面自己记着"见过谁"，把它们留在列表里，只是没有新的
// 说话时间可以更新。
func TestPeerStaysVisibleAfterItGoesQuiet(t *testing.T) {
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
		t.Fatal("beta 从列表里消失了，应当被留在列表里")
	}
	// 界面上不该再出现任何"在线/离线"的说法：只有说过话的时间和询问的结果。
	if view := m.View(); strings.Contains(view, "OFFLINE") || strings.Contains(view, "ONLINE") {
		t.Error("界面不该再渲染在线/离线这两个词")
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

// TestManualPeerCardClaimsNothing 验证手动登记的节点不会被贴上任何莫须有的状态。
//
// 以前这里写着 OFFLINE，于是 /connect 明明连上了、卡片却说对方不在线，用户只能
// 以为自己没连上。根子是"在线"这个词本身：我们从来没问过对方，凭什么下这个结论。
// 现在没问过就什么都不说，问过了才有一句有出处的说明。
func TestManualPeerCardClaimsNothing(t *testing.T) {
	m := manualModel(idA, "bob", "172.16.181.28:9000")
	view := m.View()

	for _, bad := range []string{"OFFLINE", "ONLINE", "MANUAL"} {
		if strings.Contains(view, bad) {
			t.Errorf("界面不该出现 %q", bad)
		}
	}
	// 没问过、也没说过话，卡片上就只有这个名字和一个"从未"。
	if !strings.Contains(view, "从未") {
		t.Error("没说过话的节点应当被标成「从未」")
	}
}
