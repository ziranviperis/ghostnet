package main

import (
	"errors"
	"flag"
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
	got, err := askName("fallback-name", nameFirstRun, false, nil)
	if err != nil {
		t.Fatalf("askName: %v", err)
	}
	if got != "fallback-name" {
		t.Errorf("得到 %q，期望默认值", got)
	}
}

// TestAskNameUsesTypedName 验证可交互时采用用户输入。
func TestAskNameUsesTypedName(t *testing.T) {
	got, err := askName("fallback-name", nameFirstRun, true, strings.NewReader("alice\n"))
	if err != nil {
		t.Fatalf("askName: %v", err)
	}
	if got != "alice" {
		t.Errorf("得到 %q，期望 alice", got)
	}
}

// TestAskNameEmptyInputKeepsDefault 验证直接回车时保留默认值。
func TestAskNameEmptyInputKeepsDefault(t *testing.T) {
	got, err := askName("fallback-name", nameFirstRun, true, strings.NewReader("\n"))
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
	if _, err := askName("fallback-name", nameFirstRun, true, strings.NewReader(long+"\n")); err == nil {
		t.Error("超长名字应当报错")
	}
}

// TestPlanName 钉住"什么时候问名字"。
//
// 三件事必须成立：没有名字一定要问；带上 --name 也一定要问，而且兜底是当前的名字
// （回车保持原名，而不是回落到主机名）；其余情况一个字都不问。
func TestPlanName(t *testing.T) {
	tests := []struct {
		name     string
		current  string
		reask    bool
		prompt   bool
		fallback string
		wantMode nameMode
	}{
		{name: "有名字且没带开关", current: "alice", prompt: false},
		{name: "带开关", current: "alice", reask: true, prompt: true, fallback: "alice", wantMode: nameReset},
		{name: "还没有名字", current: "", prompt: true, wantMode: nameFirstRun},
		{name: "还没有名字且带开关", current: "", reask: true, prompt: true, wantMode: nameFirstRun},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := planName(tt.current, tt.reask)
			if got.prompt != tt.prompt {
				t.Fatalf("prompt = %v，期望 %v", got.prompt, tt.prompt)
			}
			if !tt.prompt {
				return
			}
			if got.fallback != tt.fallback {
				t.Errorf("兜底 = %q，期望 %q", got.fallback, tt.fallback)
			}
			if got.mode != tt.wantMode {
				t.Errorf("mode = %v，期望 %v", got.mode, tt.wantMode)
			}
		})
	}
}

// TestParseFlagsAcceptsEveryFlag 验证四个开关都能解析到该去的地方。
func TestParseFlagsAcceptsEveryFlag(t *testing.T) {
	got, err := parseFlags([]string{"--name", "--headless", "--debug", "--no-history"})
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	if !got.promptName || !got.headless || !got.debug || !got.noHistory {
		t.Errorf("四个开关没有全部置位: %+v", got)
	}
}

// TestParseFlagsDefaults 验证不带参数时什么都没打开。
func TestParseFlagsDefaults(t *testing.T) {
	got, err := parseFlags(nil)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	if got != (options{}) {
		t.Errorf("默认值应为零值，得到 %+v", got)
	}
}

// TestParseFlagsHelpIsNotAnError 验证 -h 走的是 flag.ErrHelp，由 run 静默收下。
func TestParseFlagsHelpIsNotAnError(t *testing.T) {
	if _, err := parseFlags([]string{"--help"}); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("--help 应当返回 flag.ErrHelp，得到 %v", err)
	}
}

// TestParseFlagsRejectsRemovedSubcommands 钉住子命令确实没了。
//
// start / listen / dial / daemon 曾经是位置参数。现在一个都不认——静默忽略会让
// 老用户以为自己还在用老命令，而实际上程序已经用默认参数跑起来了。
func TestParseFlagsRejectsRemovedSubcommands(t *testing.T) {
	for _, sub := range []string{"start", "listen", "dial", "daemon"} {
		t.Run(sub, func(t *testing.T) {
			if _, err := parseFlags([]string{sub}); err == nil {
				t.Errorf("%q 应当被拒绝", sub)
			}
		})
	}
}

// TestParseFlagsNameTakesNoValue 钉住 --name 是个开关，不是取值参数。
//
// 它的职责是"重新问一次"，不是"设成这个值"：名字的价值在于它是人自己起的。
// 于是 "ghostnet --name alice" 里的 alice 是位置参数，会被挡下来，而不是被当成名字。
func TestParseFlagsNameTakesNoValue(t *testing.T) {
	if _, err := parseFlags([]string{"--name", "alice"}); err == nil {
		t.Error("--name 后面的取值应当被当成位置参数拒绝")
	}
}
