package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"

	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/protocol"
)

const defaultAddr = "127.0.0.1:9000"

// handleConn 处理单个对端连接：循环读取消息并记录日志，直到对端断开或出错。
// @param  conn 已建立的对端 TCP 连接，返回前会被关闭
func handleConn(conn net.Conn) {
	defer conn.Close()

	slog.Info("peer connected", "addr", conn.RemoteAddr())

	reader := bufio.NewReader(conn)
	for {

		m, err := protocol.ReadMessage(reader)
		if err != nil {
			if errors.Is(err, io.EOF) {
				slog.Info("peer disconnected", "addr", conn.RemoteAddr())
			} else {
				slog.Error("read failed", "addr", conn.RemoteAddr(), "err", err)
			}
			return
		}
		slog.Info("received message", "type", m.Type, "peer", m.From, "body", m.Body)
	}
}

// Listen 在默认地址上监听 TCP，逐个接受连接并交由 handleConn 处理。
func Listen() {
	addr := defaultAddr

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		slog.Error("listen failed", "addr", addr, "err", err)
		return
	}
	defer ln.Close()

	slog.Info("server listening", "addr", ln.Addr())

	for {
		conn, err := ln.Accept()
		if err != nil {
			slog.Error("accept failed", "addr", addr, "err", err)
			return
		}

		handleConn(conn)
	}
}

// Dial 连接默认地址，发送一条 greeting 消息后断开。
func Dial() {
	addr := defaultAddr

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		slog.Error("dial failed", "addr", addr, "err", err)
		return
	}
	defer conn.Close()

	if err := protocol.WriteMessage(conn, protocol.Message{Type: "greeting", From: "client", Body: "Hello, server!"}); err != nil {
		slog.Error("write failed", "addr", addr, "err", err)
		return
	}
}

// main 程序入口：初始化日志与身份，再按命令行参数分发到 listen 或 dial。
func main() {
	setupLogging()
	id, err := identity.LoadOrCreate()

	if err != nil {
		slog.Error("load or create identity failed", "err", err)
		os.Exit(1)
	}
	slog.Info("identity loaded", "id", id.ID())

	if len(os.Args) < 2 {
		fmt.Println("usage: ghostnet <listen|dial>")
		return
	}

	switch os.Args[1] {
	case "listen":
		Listen()
	case "dial":
		Dial()
	default:
		fmt.Println("usage: ghostnet <listen|dial>")
	}
}
