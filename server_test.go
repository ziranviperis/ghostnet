package main

import (
	"testing"
	"time"

	"github.com/ziranviperis/ghostnet/internal/secure"
	"github.com/ziranviperis/ghostnet/internal/transport"
)

// TestIdleConnectionIsClosed 验证一条认证之后不再发数据的连接会被 idle 超时踢掉。
//
// 这是唯一能在合理时间内验证超时行为的办法：把 idleTimeout 调到毫秒级，
// 否则测试要等整整 defaultIdleTimeout。
//
// 必须先完成握手：idle 计时发生在握手之后的读循环里，没握手时这条连接连的是
// 握手阶段，测出来的会是握手超时，而不是 idle 超时。
func TestIdleConnectionIsClosed(t *testing.T) {
	serverID, clientID := testIdentity(t), testIdentity(t)

	ln, err := transport.Listen(transport.Endpoint{Network: transport.NetworkTCP, Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	const idle = 150 * time.Millisecond
	srv := newServer(ln, serverID, secure.Profile{}, nil)
	srv.idleTimeout = idle

	go srv.serve()
	defer srv.shutdown()

	conn, err := transport.Dial(ln.Endpoint(), 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	sc, err := secure.Dial(conn, clientID, serverID.ID(), secure.Profile{})
	if err != nil {
		t.Fatalf("握手: %v", err)
	}

	// 握手完成后什么都不发，服务端应当在 idle 之后主动断开。
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}

	start := time.Now()
	if _, _, err := sc.ReadMessage(); err == nil {
		t.Fatal("连接本应被服务端关闭，却读到了数据")
	}
	elapsed := time.Since(start)

	// 下界确认超时真的被设置过，上界确认不是线程调度造成的假失败。
	if elapsed < idle/2 {
		t.Errorf("断开耗时 %v，远小于 idle 超时 %v，超时可能没生效", elapsed, idle)
	}
	if elapsed > 2*time.Second {
		t.Errorf("断开耗时 %v，远超 idle 超时 %v", elapsed, idle)
	}
}
