package main

import (
	"net"
	"testing"
	"time"
)

// TestIdleConnectionIsClosed 验证一条从不发数据的连接会被 idle 超时踢掉。
//
// 这是唯一能在合理时间内验证超时行为的办法：把 idleTimeout 调到毫秒级，
// 否则测试要等整整 defaultIdleTimeout。
func TestIdleConnectionIsClosed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	const idle = 150 * time.Millisecond
	srv := newServer(ln, nil)
	srv.idleTimeout = idle

	go srv.serve()
	defer srv.shutdown()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// 什么都不发，服务端应当在 idle 之后主动断开。
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}

	start := time.Now()
	if _, err := conn.Read(make([]byte, 1)); err == nil {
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
