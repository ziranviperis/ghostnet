package main

import (
	"crypto/ed25519"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/protocol"
	"github.com/ziranviperis/ghostnet/internal/secure"
	"github.com/ziranviperis/ghostnet/internal/transport"
)

// testIdentity 生成一个随机身份。
func testIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("生成密钥: %v", err)
	}
	return &identity.Identity{Priv: priv}
}

// peerAt 构造一个只挂一个地址的节点，模拟发现层刚报告过的对端。
func peerAt(id, name, addr string) peer.Peer {
	return peer.Peer{
		ID:   id,
		Name: name,
		Endpoints: []peer.Endpoint{{
			Endpoint: transport.Endpoint{Network: transport.NetworkTCP, Addr: addr},
			Source:   peer.SourceManual,
			LastSeen: time.Now(),
		}},
	}
}

// received 是假服务端收到的一条消息。
type received struct {
	typ  uint8
	from string
	body string
}

// TestSenderWritesChatFrame 验证投递函数确实先握手、再把一条 chat 帧送到对端。
//
// 断言的四是握手证实的身份而不是自称：对端能看到 From，而报文本里根本没有这个
// 字段，它是服务端从会话里取的。
func TestSenderWritesChatFrame(t *testing.T) {
	serverID, clientID := testIdentity(t), testIdentity(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	got := make(chan received, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		sc, err := secure.Accept(conn, serverID, secure.Profile{})
		if err != nil {
			t.Logf("服务端握手失败: %v", err)
			return
		}
		typ, body, err := sc.ReadMessage()
		if err != nil {
			t.Logf("服务端读取消息失败: %v", err)
			return
		}
		got <- received{typ: typ, from: sc.PeerID(), body: string(body)}
	}()

	to := peerAt(serverID.ID(), "alpha", ln.Addr().String())
	if _, _, err := newSender(clientID, secure.Profile{}).Send(to, "hello 世界"); err != nil {
		t.Fatalf("Send: %v", err)
	}

	select {
	case r := <-got:
		if r.typ != uint8(protocol.TypeChat) {
			t.Errorf("帧类型 = %d，期望 chat(%d)", r.typ, uint8(protocol.TypeChat))
		}
		if r.body != "hello 世界" {
			t.Errorf("正文 = %q", r.body)
		}
		if r.from != clientID.ID() {
			t.Errorf("服务端看到发送者是 %q，期望握手证实的 %q", r.from, clientID.ID())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("对端没有收到消息")
	}
}

// TestSenderRejectsWrongPeerIdentity 验证投递会核对对端身份。
//
// 发现层的 announce 只是一条线索：如果那个地址上实际是另一个人（或者有人想
// 冒充），握手仍会成功，但身份对不上，投递必须失败。这条测试钉住的正是这一点。
func TestSenderRejectsWrongPeerIdentity(t *testing.T) {
	expectedID, actualID, clientID := testIdentity(t), testIdentity(t), testIdentity(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		// 握手会成功，但对面不是调用方期望的那个人。
		_, _ = secure.Accept(conn, actualID, secure.Profile{})
	}()

	to := peerAt(expectedID.ID(), "alpha", ln.Addr().String())
	_, kind, err := newSender(clientID, secure.Profile{}).Send(to, "hi")
	if err == nil {
		t.Fatal("对端身份不符时投递应当失败")
	}
	if kind != peer.FailureAuth {
		t.Errorf("失败归类是 %v，期望 %v", kind, peer.FailureAuth)
	}
	if !strings.Contains(err.Error(), "认证失败") {
		t.Errorf("错误应当说明是认证失败，实际：%v", err)
	}
}

// TestSenderReportsUnreachable 验证连不上时的错误带上目标地址：REPL 依赖这一点
// 打出「发送失败：连不上 <addr>」，把错误原样透传会丢掉地址。
func TestSenderReportsUnreachable(t *testing.T) {
	me := testIdentity(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	// 立刻关掉：这个地址上没有人在监听。
	if err := ln.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	_, _, err = newSender(me, secure.Profile{}).Send(peerAt("peer", "", addr), "hi")
	if err == nil {
		t.Fatal("往一个没有监听的地址发送应当失败")
	}
	if !strings.Contains(err.Error(), "连不上") || !strings.Contains(err.Error(), addr) {
		t.Errorf("错误信息应当带上目标地址 %s，实际：%v", addr, err)
	}
}

// peerWithAddrs 构造一个挂多个地址的节点。
//
// 参数顺序就是期望的尝试顺序：Candidates 对同来源按新鲜度降序，所以下标 0 的时间
// 戳最新、排在最前。
func peerWithAddrs(id string, addrs ...string) peer.Peer {
	now := time.Now()
	p := peer.Peer{ID: id}
	for i, a := range addrs {
		p.Endpoints = append(p.Endpoints, peer.Endpoint{
			Endpoint: transport.Endpoint{Network: transport.NetworkTCP, Addr: a},
			Source:   peer.SourceAnnounce,
			LastSeen: now.Add(-time.Duration(i) * time.Second),
		})
	}
	return p
}

// testEndpoint 构造一个只用于状态记录的地址，不需要真的可达。
func testEndpoint(addr string) peer.Endpoint {
	return peer.Endpoint{Endpoint: transport.Endpoint{Network: transport.NetworkTCP, Addr: addr}}
}

// TestAttemptTimeoutSplitsDialBudget 验证拨号预算按候选数摊分。
//
// 三个地址各自等 3 秒就是 9 秒，用户看到的是「转圈然后失败」。
func TestAttemptTimeoutSplitsDialBudget(t *testing.T) {
	cases := []struct {
		n    int
		want time.Duration
	}{
		{0, dialTimeout},
		{1, dialTimeout},
		{2, 1500 * time.Millisecond},
		{3, time.Second},
		{4, time.Second},
		{10, minAttemptTimeout},
	}

	for _, tc := range cases {
		if got := attemptTimeout(tc.n); got != tc.want {
			t.Errorf("attemptTimeout(%d) = %v，期望 %v", tc.n, got, tc.want)
		}
	}
}

// TestPlanSkipsAddressThatJustFailed 验证失败过的地址在冷却窗口内被跳过。
func TestPlanSkipsAddressThatJustFailed(t *testing.T) {
	s := newSender(testIdentity(t), secure.Profile{})
	ep := testEndpoint("10.0.0.1:9000")
	s.recordFailure(ep.Key())

	ready, backedOff := s.plan([]peer.Endpoint{ep}, time.Now())
	if len(ready) != 0 {
		t.Errorf("刚失败的地址仍被排进了尝试队列：%+v", ready)
	}
	if len(backedOff) != 1 {
		t.Errorf("失败地址应当被记入冷却：%+v", backedOff)
	}
}

// TestPlanRecoversAfterCooldown 验证冷却窗口过去之后地址重新可用。
func TestPlanRecoversAfterCooldown(t *testing.T) {
	s := newSender(testIdentity(t), secure.Profile{})
	ep := testEndpoint("10.0.0.1:9000")
	s.recordFailure(ep.Key())

	ready, _ := s.plan([]peer.Endpoint{ep}, time.Now().Add(failureCooldown+time.Millisecond))
	if len(ready) != 1 {
		t.Fatalf("冷却过去之后应当重新可用，实际 ready=%+v", ready)
	}
}

// TestPlanRecoversAfterSuccess 验证成功会立刻清掉失败标记，不必等冷却走完。
func TestPlanRecoversAfterSuccess(t *testing.T) {
	s := newSender(testIdentity(t), secure.Profile{})
	ep := testEndpoint("10.0.0.1:9000")
	s.recordFailure(ep.Key())
	s.recordSuccess(ep.Key())

	if ready, _ := s.plan([]peer.Endpoint{ep}, time.Now()); len(ready) != 1 {
		t.Errorf("成功之后应当立刻可用，实际被跳过了")
	}
}

// TestPlanPutsLastSuccessFirst 验证上次成功过的地址被提到最前（粘性）。
func TestPlanPutsLastSuccessFirst(t *testing.T) {
	s := newSender(testIdentity(t), secure.Profile{})
	first := testEndpoint("10.0.0.1:9000")
	second := testEndpoint("10.0.0.2:9000")

	s.recordSuccess(second.Key())

	ready, _ := s.plan([]peer.Endpoint{first, second}, time.Now())
	if len(ready) != 2 {
		t.Fatalf("期望 2 个候选，实际 %d 个", len(ready))
	}
	if ready[0].Key() != second.Key() {
		t.Errorf("首选是 %q，期望上次成功的那个", ready[0].Addr)
	}
}

// TestSendTriesNextAddressWhenFirstIsDead 验证首选地址不通时会继续试下一个。
func TestSendTriesNextAddressWhenFirstIsDead(t *testing.T) {
	serverID, clientID := testIdentity(t), testIdentity(t)

	// 一个已经关掉的端口：连它必然被拒。
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	deadAddr := dead.Addr().String()
	if err := dead.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	live, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer live.Close()

	got := make(chan string, 1)
	go func() {
		conn, err := live.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		sc, err := secure.Accept(conn, serverID, secure.Profile{})
		if err != nil {
			t.Logf("服务端握手失败: %v", err)
			return
		}
		_, body, err := sc.ReadMessage()
		if err != nil {
			t.Logf("服务端读取消息失败: %v", err)
			return
		}
		got <- string(body)
	}()

	to := peerWithAddrs(serverID.ID(), deadAddr, live.Addr().String())
	if _, _, err := newSender(clientID, secure.Profile{}).Send(to, "second-address-works"); err != nil {
		t.Fatalf("Send: %v", err)
	}

	select {
	case body := <-got:
		if body != "second-address-works" {
			t.Errorf("收到 %q", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("第二个地址没有收到消息")
	}
}

// TestSendFailsFastWhenAllAddressesJustFailed 验证全部地址都在冷却里时立刻报错，
// 而不是又挨一轮超时。
func TestSendFailsFastWhenAllAddressesJustFailed(t *testing.T) {
	s := newSender(testIdentity(t), secure.Profile{})
	to := peerWithAddrs("peer", "10.255.255.1:9000")
	s.recordFailure(to.Endpoints[0].Key())

	_, kind, err := s.Send(to, "hi")
	if err == nil {
		t.Fatal("全部地址都在冷却里时应当失败")
	}
	if kind != peer.FailureCooldown {
		t.Errorf("失败归类是 %v，期望 %v", kind, peer.FailureCooldown)
	}
	if !strings.Contains(err.Error(), "刚刚失败过") {
		t.Errorf("错误应当说明地址在冷却中，实际：%v", err)
	}
}

// TestSendWithoutAddress 验证没有地址时不 panic，而是给出明确错误。
func TestSendWithoutAddress(t *testing.T) {
	s := newSender(testIdentity(t), secure.Profile{})
	_, kind, err := s.Send(peer.Peer{ID: "peer"}, "hi")
	if err == nil {
		t.Fatal("没有地址时发送应当失败")
	}
	if kind != peer.FailureUnreachable {
		t.Errorf("失败归类是 %v，期望 %v", kind, peer.FailureUnreachable)
	}
}

// TestProbeHandshakesWithoutSending 验证询问只握手、不写任何帧。
//
// 这是"询问"和"发消息"的唯一区别，也是它便宜的原因：对端会看到一条连上又断开的
// 连接，而不是一条需要被展示、被落盘的消息。如果这里写出去一帧，对端的会话里就会
// 凭空多出一条空消息。
func TestProbeHandshakesWithoutSending(t *testing.T) {
	serverID, clientID := testIdentity(t), testIdentity(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	// 服务端握手之后只等着读：读到的必须是"连接结束"，而不是一条消息。
	readErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		sc, err := secure.Accept(conn, serverID, secure.Profile{})
		if err != nil {
			readErr <- err
			return
		}
		_, _, err = sc.ReadMessage()
		readErr <- err
	}()

	if err := newSender(clientID, secure.Profile{}).Probe(peerAt(serverID.ID(), "alpha", ln.Addr().String())); err != nil {
		t.Fatalf("Probe: %v", err)
	}

	select {
	case err := <-readErr:
		if err == nil {
			t.Fatal("询问不该写任何帧，服务端却读到了一条消息")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("服务端一直没结束读取")
	}
}

// TestProbeFailureSharesCooldownWithSend 验证询问失败之后紧接着发消息会立刻报冷却。
//
// 询问和投递共用同一个 sender 的意义就在这里：刚被确认关着的那扇门不该再被撞一次，
// 否则用户按下回车要多等三秒才看到和刚才一样的结果。
func TestProbeFailureSharesCooldownWithSend(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	// 立刻关掉：这个地址上没有人在监听。
	if err := ln.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	s := newSender(testIdentity(t), secure.Profile{})
	to := peerAt("peer", "", addr)

	if err := s.Probe(to); err == nil {
		t.Fatal("往一个没有监听的地址询问应当失败")
	}

	_, kind, err := s.Send(to, "hi")
	if err == nil {
		t.Fatal("询问刚失败过，发消息也应当失败")
	}
	if kind != peer.FailureCooldown {
		t.Errorf("失败归类是 %v，期望 %v（不该再撞一次同一个地址）", kind, peer.FailureCooldown)
	}
}
