package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ziranviperis/ghostnet/internal/peer"
)

// runCmd 把一个 tea.Cmd 跑到底。
//
// tea.Batch 返回的是一个装着若干子命令的 BatchMsg，调用一次只拿到这个盒子，
// 里面的命令要自己再执行——测试里忘了这一点，症状是"什么都没发生"。
func runCmd(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	if batch, ok := cmd().(tea.BatchMsg); ok {
		for _, c := range batch {
			runCmd(c)
		}
	}
}

// enterInList 模拟"焦点在左栏时按下回车"。
func enterInList(m Model) (Model, tea.Cmd) {
	m.focus = focusList
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return updated.(Model), cmd
}

// TestEnterInListProbesAndTakesFocus 验证回车既是"我要跟这个人说话"，也是一次询问。
//
// 这条是整套询问机制的入口：↑↓ 扫列表时一个字节都不发出去，只有回车这个明确的
// 意图才值得拨一条连接。同时焦点必须交回输入框，否则用户下一步敲的字会掉进列表。
func TestEnterInListProbesAndTakesFocus(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))

	var probed []peer.Peer
	m.deps.Probe = func(p peer.Peer) error {
		probed = append(probed, p)
		return nil
	}

	m, cmd := enterInList(m)
	if cmd == nil {
		t.Fatal("回车后应当返回询问的 tea.Cmd")
	}
	if m.focus != focusInput {
		t.Error("回车之后焦点应当交回输入框")
	}
	runCmd(cmd)

	if len(probed) != 1 || probed[0].ID != idA {
		t.Fatalf("询问了 %+v，期望恰好问一次 alpha", probed)
	}
}

// TestScanningListSendsNoProbes 验证上下扫动列表不会触发任何拨号。
//
// 这一条决定了询问的成本模型：列表可以随便翻，只有按下回车才花钱。少了它，
// 一次三秒的按键扫动就是几十条连接。
func TestScanningListSendsNoProbes(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"), samplePeer(idB, "beta"))
	m.focus = focusList

	probes := 0
	m.deps.Probe = func(peer.Peer) error { probes++; return nil }

	for _, k := range []tea.KeyMsg{
		{Type: tea.KeyDown}, {Type: tea.KeyDown}, {Type: tea.KeyUp}, {Type: tea.KeyUp},
	} {
		updated, cmd := m.Update(k)
		m = updated.(Model)
		runCmd(cmd)
	}
	if probes != 0 {
		t.Errorf("扫列表时拨了 %d 次号，期望 0 次", probes)
	}
}

// TestProbeIsRateLimited 验证同一个对端在 probeInterval 之内不会被问第二次。
func TestProbeIsRateLimited(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))
	m.deps.Probe = func(peer.Peer) error { return nil }
	p := m.nodes[0].peer

	first := m.probe(p)
	if first == nil {
		t.Fatal("第一次询问应当发出")
	}
	// 结果还没回来，也不该允许第二次拨号。
	if again := m.probe(p); again != nil {
		t.Error("同一轮里不该并发问同一个对端")
	}
	m.applyProbe(first().(probeMsg))

	if again := m.probe(p); again != nil {
		t.Error("十秒之内不该再问一次")
	}

	// 把上一次询问的时间推远，限流就应当放开。
	st := m.probes[p.ID]
	st.at = time.Now().Add(-2 * probeInterval)
	m.probes[p.ID] = st
	if again := m.probe(p); again == nil {
		t.Error("过了限流窗口之后应当可以再问")
	}
}

// TestStaleProbeResultIsIgnored 验证迟到的旧结果不会覆盖新结论。
func TestStaleProbeResultIsIgnored(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))
	m.deps.Probe = func(peer.Peer) error { return nil }
	p := m.nodes[0].peer

	cmd := m.probe(p)
	if cmd == nil {
		t.Fatal("应当发出第一次询问")
	}
	oldAt := m.probes[p.ID].at

	// 假装这轮结果丢了、窗口过后又问了一次，这次成功。
	st := m.probes[p.ID]
	st.pending = false
	st.ok = true
	st.at = oldAt.Add(time.Minute)
	m.probes[p.ID] = st

	m.applyProbe(probeMsg{id: p.ID, at: oldAt, err: errors.New("没人应答")})

	if st := m.probes[p.ID]; !st.ok {
		t.Error("迟到的失败结果不该把新的成功覆盖掉")
	}
}

// TestProbeResultDecays 验证询问结果会过期：一分钟之后结论退成灰色。
//
// 一次成功的询问只证明那一刻通路是好的，所以"可达"不能一直绿着。字可以留着，
// 颜色必须退——同时第二行会写出"5m前问过"，把时间补上。
func TestProbeResultDecays(t *testing.T) {
	m := testModel(120, 30, samplePeer(idA, "alpha"))
	m.deps.Probe = func(peer.Peer) error { return nil }
	p := m.nodes[0].peer

	cmd := m.probe(p)
	if cmd == nil {
		t.Fatal("应当发出询问")
	}
	next, _ := m.Update(cmd())
	m = next.(Model)

	text, color := m.probeStatus(m.nodes[0])
	if text != "可达" || color != colGreen {
		t.Fatalf("刚问通的节点应当是绿色的「可达」，实际 %q / %v", text, color)
	}
	if !strings.Contains(m.View(), "可达") {
		t.Errorf("卡片上没有「可达」：\n%s", m.View())
	}

	// 让它老五分钟。
	st := m.probes[p.ID]
	st.at = time.Now().Add(-5 * time.Minute)
	m.probes[p.ID] = st

	if text, color := m.probeStatus(m.nodes[0]); color != colFaint {
		t.Errorf("过期的结论应当退成灰色，实际 %q / %v", text, color)
	}
	if !strings.Contains(m.View(), "5m前问过") {
		t.Errorf("第二行应当写出多久以前问的：\n%s", m.View())
	}
}

// TestFailedProbeSaysNoReply 验证问过但没人应答与从来没问过是两种写法。
func TestFailedProbeSaysNoReply(t *testing.T) {
	m := testModel(120, 30, samplePeer(idA, "alpha"))

	if view := m.View(); strings.Contains(view, "无回应") {
		t.Fatal("还没问过就不该说无回应")
	}

	p := m.nodes[0].peer
	at := time.Now()
	m.probes[p.ID] = probeState{at: at}
	m.applyProbe(probeMsg{id: p.ID, at: at, err: errors.New("连不上")})

	if !strings.Contains(m.View(), "无回应") {
		t.Errorf("问空了应当明说「无回应」，实际：\n%s", m.View())
	}
}

// TestProbeDoesNotReorderList 验证询问结果绝不参与排序。
//
// 排序只看"最后一次成功说话"。刚被问空的联系人如果因此沉到列表底部，用户按的
// 名字就会在手指底下跳走——比一个不准确的状态更糟。
func TestProbeDoesNotReorderList(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"), samplePeer(idB, "beta"))

	long := time.Now().Add(-time.Hour)
	m.deps.Store.MarkSpoke(idA, long)
	m.deps.Store.MarkSpoke(idB, long.Add(time.Minute))
	m.refresh()

	if got := m.nodes[0].peer.ID; got != idB {
		t.Fatalf("列表首位是 %q，期望最近说过话的 beta", got)
	}

	// 给排在后面的 alpha 一次成功的询问，它也不该因此跳到前面。
	at := time.Now()
	m.probes[idA] = probeState{at: at}
	m.applyProbe(probeMsg{id: idA, at: at})
	m.refresh()

	if got := m.nodes[0].peer.ID; got != idB {
		t.Errorf("询问成功之后 alpha 跳到了首位，排序被询问结果污染了")
	}
}

// TestBootSweepProbesOnlyPinnedPeers 验证开机点名叫的是固定联系人，并且排了两轮。
func TestBootSweepProbesOnlyPinnedPeers(t *testing.T) {
	store := peer.NewStore()
	store.AddManual(idA, "alpha", ep("172.16.181.28:9101"))
	store.Observe(peer.Observation{ID: idB, Name: "beta", Addr: ep("172.16.181.29:9101"), At: time.Now()})

	m := New(Deps{SelfID: strings.Repeat("0", 32), SelfName: "tester", Store: store})
	m.width, m.height = 100, 30
	m.refresh()

	var probed []string
	m.deps.Probe = func(p peer.Peer) error {
		probed = append(probed, p.ID)
		return nil
	}

	// 只跑这一轮询问本身，不走 Update：更新之后还会排下一轮的定时器，那是 15 秒
	// 之后的事，测试没有理由等它。
	for _, c := range m.sweepOnce() {
		runCmd(c)
	}

	if len(probed) != 1 || probed[0] != idA {
		t.Errorf("点名了 %v，期望只问手动登记的 alpha", probed)
	}
}

// TestSweepStopsAfterLastRound 验证最后一轮之后不再排新的点名定时器。
//
// 这里只判断"排没排下一轮"，不执行定时器：那是一次真的 15 秒等待。没有固定联系人
// 时，一轮点名剩下的全部内容就是那个定时器，于是 cmd 是否为 nil 恰好就是答案。
func TestSweepStopsAfterLastRound(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))

	if cmd := m.sweep(sweepRounds); cmd != nil {
		t.Error("最后一轮之后不该再安排新的点名")
	}
	if cmd := m.sweep(sweepRounds - 1); cmd == nil {
		t.Error("倒数第二轮应当安排下一轮点名，否则两轮点名根本没发生")
	}
}
