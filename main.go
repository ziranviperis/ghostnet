package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

	reader := bufio.NewReader(conn)
	for {

		line, err := reader.ReadString('\n')

		if line != "" {
			var m Message
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				slog.Warn("failed to unmarshal message", "addr", conn.RemoteAddr(), "err", err)
			} else {
				slog.Info("received message",
					"addr", conn.RemoteAddr(),
					"type", m.Type,
					"peer", m.From,
					"body", m.Body,
				)
			}
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				slog.Info("client disconnected", "addr", conn.RemoteAddr())
			} else {
				slog.Warn("read failed", "addr", conn.RemoteAddr(), "err", err)
			}
			return
		}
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

	if err := writerMessage(conn, Message{Type: "greeting", From: "client", Body: "Hello, server!"}); err != nil {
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
