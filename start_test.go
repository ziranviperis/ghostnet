package main

import (
	"io"
	"strings"
	"testing"
)

// TestReadLineKeepsRemainingInput 验证只读一行、不多吃后面的字节。
//
// 这个属性很关键：读完之后 REPL 还要从同一个 stdin 继续读命令。用 bufio.Reader 会
// 把后面的内容一起缓进它自己的缓冲里，那些输入就等于凭空消失了。
func TestReadLineKeepsRemainingInput(t *testing.T) {
	r := strings.NewReader("alice\n/peers\n/quit\n")

	line, err := readLine(r)
	if err != nil {
		t.Fatalf("readLine: %v", err)
	}
	if line != "alice" {
		t.Errorf("读到 %q，期望 alice", line)
	}

	rest, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(rest) != "/peers\n/quit\n" {
		t.Errorf("剩下的输入是 %q，期望完整保留", rest)
	}
}

// TestReadLineStripsCarriageReturn 验证 Windows 换行 \r\n 被正确处理。
func TestReadLineStripsCarriageReturn(t *testing.T) {
	line, err := readLine(strings.NewReader("alice\r\n"))
	if err != nil {
		t.Fatalf("readLine: %v", err)
	}
	if line != "alice" {
		t.Errorf("读到 %q，期望 alice", line)
	}
}

// TestReadLineHandlesEOFWithoutNewline 验证最后一行没有换行时也能读出来。
func TestReadLineHandlesEOFWithoutNewline(t *testing.T) {
	line, err := readLine(strings.NewReader("alice"))
	if err != nil {
		t.Fatalf("readLine: %v", err)
	}
	if line != "alice" {
		t.Errorf("读到 %q，期望 alice", line)
	}
}

// TestReadLineEmptyOnEOF 验证什么都没有时返回错误而不是空字符串。
func TestReadLineEmptyOnEOF(t *testing.T) {
	if _, err := readLine(strings.NewReader("")); err == nil {
		t.Error("空输入应当返回错误")
	}
}

// TestAskNameFallsBackWithoutTTY 验证没有终端时不阻塞、直接用默认值。
//
// 跑在管道、服务或脚本里时没有人能回答提示，卡在那里等输入比用默认值糟糕得多。
func TestAskNameFallsBackWithoutTTY(t *testing.T) {
	got, err := askName("fallback-name", false, nil)
	if err != nil {
		t.Fatalf("askName: %v", err)
	}
	if got != "fallback-name" {
		t.Errorf("得到 %q，期望默认值", got)
	}
}

// TestAskNameUsesTypedName 验证可交互时采用用户输入。
func TestAskNameUsesTypedName(t *testing.T) {
	got, err := askName("fallback-name", true, strings.NewReader("alice\n"))
	if err != nil {
		t.Fatalf("askName: %v", err)
	}
	if got != "alice" {
		t.Errorf("得到 %q，期望 alice", got)
	}
}

// TestAskNameEmptyInputKeepsDefault 验证直接回车时保留默认值。
func TestAskNameEmptyInputKeepsDefault(t *testing.T) {
	got, err := askName("fallback-name", true, strings.NewReader("\n"))
	if err != nil {
		t.Fatalf("askName: %v", err)
	}
	if got != "fallback-name" {
		t.Errorf("得到 %q，期望回落到默认值", got)
	}
}

// TestAskNameRejectsTooLong 验证超长名字被拒，而不是静默截断。
func TestAskNameRejectsTooLong(t *testing.T) {
	long := strings.Repeat("a", 200)
	if _, err := askName("fallback-name", true, strings.NewReader(long+"\n")); err == nil {
		t.Error("超长名字应当报错")
	}
}
