package main

import (
	"fmt"
	"log/slog"
	"net"
	"os"
)

type Peer struct {
	Nick    string
	TCPPort int
}

func (p Peer) Addr() string {
	return fmt.Sprintf("127.0.0.1:%d", p.TCPPort)
}

func main() {

	addr := "127.0.0.1:9000"

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	})))

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		slog.Error("listen failed", "addr", addr, "err", err)
		return
	}
	defer ln.Close()

	slog.Info("server listening", "addr", ln.Addr())

	go func() {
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
	}()

	conn, err := ln.Accept()
	if err != nil {
		slog.Error("accept failed", "addr", addr, "err", err)
		return
	}

	defer conn.Close()

	slog.Info("received connection", "addr", conn.RemoteAddr())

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
