package main

import (
	"bufio"
	"crypto/ed25519"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/protocol"
)

// TestSenderWritesChatFrame 验证注入给前端的发送函数写出的确实是那条 chat 帧：
// 类型、发送者身份与正文都与收敛前两份实现的行为一致。
func TestSenderWritesChatFrame(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	me := &identity.Identity{Priv: priv}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	got := make(chan protocol.Message, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		m, err := protocol.ReadMessage(bufio.NewReader(conn))
		if err != nil {
			return
		}
		got <- m
	}()

	to := peer.Peer{ID: "peer", Name: "alpha", Addr: ln.Addr().String()}
	if err := (sender{me: me}).Send(to, "hello 世界"); err != nil {
		t.Fatalf("Send: %v", err)
	}

	select {
	case m := <-got:
		if m.Type != "chat" {
			t.Errorf("Type = %q，期望 chat", m.Type)
		}
		if m.From != me.ID() {
			t.Errorf("From = %q，期望自己的 ID %q", m.From, me.ID())
		}
		if m.Body != "hello 世界" {
			t.Errorf("Body = %q", m.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("对端没有收到消息")
	}
}

// TestSenderReportsUnreachable 验证连不上时的错误带上目标地址：REPL 依赖这一点
// 打出「发送失败：连不上 <addr>」，把错误原样透传会丢掉地址。
func TestSenderReportsUnreachable(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	me := &identity.Identity{Priv: priv}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	// 立刻关掉：这个地址上没有人在监听。
	if err := ln.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	err = (sender{me: me}).Send(peer.Peer{ID: "peer", Addr: addr}, "hi")
	if err == nil {
		t.Fatal("往一个没有监听的地址发送应当失败")
	}
	if !strings.Contains(err.Error(), "连不上") || !strings.Contains(err.Error(), addr) {
		t.Errorf("错误信息应当带上目标地址 %s，实际：%v", addr, err)
	}
}
