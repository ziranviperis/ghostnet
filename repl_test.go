package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/protocol"
	"github.com/ziranviperis/ghostnet/internal/transport"
)

// TestDeliverWithoutSendFuncReportsInsteadOfPanicking 验证漏设 sendFn 时给出提示
// 而不是崩掉。
//
// repl 没有构造器可以兜底，所以检查放在 deliver 入口。生产路径由 main 注入，
// 这里是防止将来新增的调用方漏配——裸 nil 调用常常发生在连接 goroutine 里，
// 一次漏配就是整个进程消失在一个和发送毫无关系的堆栈上。
func TestDeliverWithoutSendFuncReportsInsteadOfPanicking(t *testing.T) {
	var buf bytes.Buffer
	r := &repl{store: peer.NewStore(), out: &buf}

	r.deliver(peer.Peer{ID: "abc", Name: "alpha"}, "hi")

	got := buf.String()
	if !strings.Contains(got, "发送失败") {
		t.Errorf("输出是 %q，应当包含「发送失败」", got)
	}
	if !strings.Contains(got, "发送功能未初始化") {
		t.Errorf("输出是 %q，应当说明是发送功能没配置", got)
	}
}

// TestDeliverGoesThroughInjectedFunc 验证正常路径确实经由注入的函数投递，
// 并如实回报结果。这条同时钉住 printLine 的输出目标可注入这件事。
func TestDeliverGoesThroughInjectedFunc(t *testing.T) {
	var buf bytes.Buffer
	var gotTo peer.Peer
	var gotBody string

	r := &repl{
		store: peer.NewStore(),
		out:   &buf,
		sendFn: func(to peer.Peer, body string) (peer.Reach, peer.Failure, error) {
			gotTo, gotBody = to, body
			return peer.Reach{}, peer.FailureNone, nil
		},
	}

	r.deliver(peer.Peer{ID: "abc", Name: "alpha"}, "hi")

	if gotTo.ID != "abc" {
		t.Errorf("投给 %q，期望 abc", gotTo.ID)
	}
	if gotBody != "hi" {
		t.Errorf("正文是 %q，期望 hi", gotBody)
	}
	if want := "-> alpha: hi"; !strings.Contains(buf.String(), want) {
		t.Errorf("输出是 %q，应当包含 %q", buf.String(), want)
	}
}

// TestDeliverWithoutNameFallsBackToShortID 验证没拿到名字时退回 ID 短形式，
// 而不是打出一行前缀空白的输出。
func TestDeliverWithoutNameFallsBackToShortID(t *testing.T) {
	var buf bytes.Buffer
	r := &repl{
		store: peer.NewStore(),
		out:   &buf,
		sendFn: func(peer.Peer, string) (peer.Reach, peer.Failure, error) {
			return peer.Reach{}, peer.FailureNone, nil
		},
	}

	id := "0123456789abcdef0123456789abcdef"
	r.deliver(peer.Peer{ID: id}, "hi")

	if want := "-> 01234567: hi"; !strings.Contains(buf.String(), want) {
		t.Errorf("输出是 %q，应当包含 %q", buf.String(), want)
	}
}

// TestOnMessageShowsSessionAddress 验证 REPL 打出来的入站消息带上会话地址，
// 且「实际接入的 socket 地址」与「对端自报的监听地址」分开呈现。
func TestOnMessageShowsSessionAddress(t *testing.T) {
	var buf bytes.Buffer
	r := &repl{store: peer.NewStore(), me: testIdentity(t), out: &buf}

	r.onMessage(peer.Reach{
		Actual:   transport.Endpoint{Network: transport.NetworkTCP, Addr: "172.16.181.165:60218"},
		Declared: []transport.Endpoint{{Network: transport.NetworkTCP, Addr: "172.16.181.165:9101"}},
	}, protocol.Message{Type: protocol.TypeChat, From: "abcdef0123456789abcdef0123456789", Body: "hi"})

	got := buf.String()
	for _, want := range []string{"60218", "声明", "9101", "hi"} {
		if !strings.Contains(got, want) {
			t.Errorf("输出 %q 里应当出现 %q", got, want)
		}
	}
}

// TestDeliverShowsUsedAddress 验证发送成功时把实际使用的地址打印出来。
func TestDeliverShowsUsedAddress(t *testing.T) {
	var buf bytes.Buffer
	r := &repl{
		store: peer.NewStore(),
		me:    testIdentity(t),
		out:   &buf,
		sendFn: func(peer.Peer, string) (peer.Reach, peer.Failure, error) {
			return peer.Reach{Actual: transport.Endpoint{Network: transport.NetworkTCP, Addr: "10.0.0.1:9000"}}, peer.FailureNone, nil
		},
	}

	r.deliver(peer.Peer{ID: "abc", Name: "alpha"}, "hi")

	if got := buf.String(); !strings.Contains(got, "10.0.0.1:9000") {
		t.Errorf("输出 %q 应当带上实际使用的地址", got)
	}
}
