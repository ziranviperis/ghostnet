package protocol

import (
	"bufio"
	"encoding/json"
	"net"
	"testing"
	"time"
)

// TestWriteMessageFraming 验证写出的一条消息以换行结尾且可被完整解析。
// @param  t 测试上下文
func TestWriteMessageFraming(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	go WriteMessage(a, Message{Type: "chat", From: "alice", Body: "hello"})

	reader := bufio.NewReader(b)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("ReadString: %v", err)
	}
	var m Message
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	want := Message{Type: "chat", From: "alice", Body: "hello"}
	if m != want {
		t.Errorf("got %+v, want %+v", m, want)
	}
}

// TestTwoMessagesStaySeparate 验证连续写出的两条消息不会粘连。
// @param  t 测试上下文
func TestTwoMessagesStaySeparate(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	b.SetReadDeadline(time.Now().Add(2 * time.Second)) // ← 见下

	go func() {
		WriteMessage(a, Message{Type: "chat", From: "alice", Body: "first"})
		WriteMessage(a, Message{Type: "chat", From: "alice", Body: "second"})
	}()

	reader := bufio.NewReader(b)
	for i, want := range []string{"first", "second"} {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("message %d: ReadString: %v", i, err)
		}
		var m Message
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("message %d: Unmarshal: %v", i, err)
		}
		if m.Body != want {
			t.Errorf("message %d: Body = %q, want %q", i, m.Body, want)
		}
	}
}
