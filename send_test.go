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

		sc, err := secure.Accept(conn, serverID)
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
	if err := (sender{me: clientID}).Send(to, "hello 世界"); err != nil {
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
		_, _ = secure.Accept(conn, actualID)
	}()

	to := peerAt(expectedID.ID(), "alpha", ln.Addr().String())
	err = (sender{me: clientID}).Send(to, "hi")
	if err == nil {
		t.Fatal("对端身份不符时投递应当失败")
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

	err = (sender{me: me}).Send(peerAt("peer", "", addr), "hi")
	if err == nil {
		t.Fatal("往一个没有监听的地址发送应当失败")
	}
	if !strings.Contains(err.Error(), "连不上") || !strings.Contains(err.Error(), addr) {
		t.Errorf("错误信息应当带上目标地址 %s，实际：%v", addr, err)
	}
}
