package main

import (
	"fmt"
	"net"
)

type Peer struct {
	Nick    string
	TCPPort int
}

func (p Peer) Addr() string {
	return fmt.Sprintf("127.0.0.1:%d", p.TCPPort)
}

func main() {

	ln, err := net.Listen("tcp", "127.0.0.1:9000")
	if err != nil {
		fmt.Println("Error starting server:", err)
		return
	}
	defer ln.Close()

	fmt.Println("server listening on", ln.Addr())

	conn, err := ln.Accept()
	if err != nil {
		fmt.Println("Error accept connect:", err)
		return
	}
	defer conn.Close()

	fmt.Println("received connect:", conn.RemoteAddr())

	_, err = conn.Write([]byte("Hello from server"))
	if err != nil {
		fmt.Println("Error writing to connection:", err)
		return
	}
}
