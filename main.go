package main

import (
	"fmt"
	"log/slog"
	"net"
	"os"
)

const defaultAddr = "127.0.0.1:9000"

type Peer struct {
	Nick    string
	TCPPort int
}

func (p Peer) Addr() string {
	return fmt.Sprintf("127.0.0.1:%d", p.TCPPort)
}

func handleConn(conn net.Conn) {
	defer conn.Close()

	slog.Info("peer connected", "addr", conn.RemoteAddr())

	buf := make([]byte, 1024)
	n, err := conn.Read(buf)
	if err != nil {
		slog.Warn("read failed", "addr", conn.RemoteAddr(), "err", err)
		return // ← 只退出这条连接
	}
	slog.Info("received data", "addr", conn.RemoteAddr(), "data", string(buf[:n]))

	_, err = conn.Write([]byte("Hello from server"))
	if err != nil {
		slog.Error("write failed", "addr", conn.RemoteAddr(), "err", err)
		return
	}
}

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

func Dial() {
	addr := defaultAddr

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		slog.Error("dial failed", "addr", addr, "err", err)
		return
	}
	defer conn.Close()

	_, err = conn.Write([]byte("Hello from client"))
	if err != nil {
		slog.Error("write failed", "addr", addr, "err", err)
		return
	}

	buf := make([]byte, 1024)
	n, err := conn.Read(buf)
	if err != nil {
		slog.Error("read failed", "addr", addr, "err", err)
		return
	}
	slog.Info("received data", "addr", conn.RemoteAddr(), "data", string(buf[:n]))

	_, err = conn.Write([]byte("Hello from server"))
	if err != nil {
		slog.Error("write failed", "addr", addr, "err", err)
		return
	}
}

func main() {

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	})))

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
