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

// TestDecideName 钉住"什么时候问名字、什么时候直接用命令行给的"。
//
// 优先级是有讲究的：命令行给了值就直接用，哪怕还没有名字也照样不问——管道、
// 服务、脚本里没有人能回答提问，那是它们唯一的改名途径。
func TestDecideName(t *testing.T) {
	tests := []struct {
		name     string
		current  string
		given    string
		reask    bool
		prompt   bool
		wantName string
		fallback string
		mode     nameMode
	}{
		{name: "有名字且什么都没给", current: "alice"},
		{name: "有名字且给了值", current: "alice", given: "bob", wantName: "bob"},
		{name: "有名字且不带值", current: "alice", reask: true, prompt: true, fallback: "alice", mode: nameReset},
		{name: "还没名字", current: "", prompt: true, mode: nameFirstRun},
		{name: "还没名字且不带值", current: "", reask: true, prompt: true, mode: nameFirstRun},
		{name: "还没名字但给了值", current: "", given: "bob", wantName: "bob"},
		{name: "给了值同时又不带值", current: "alice", given: "bob", reask: true, wantName: "bob"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := decideName(tt.current, tt.given, tt.reask)
			if got.prompt != tt.prompt {
				t.Fatalf("prompt = %v，期望 %v", got.prompt, tt.prompt)
			}
			if got.name != tt.wantName {
				t.Errorf("name = %q，期望 %q", got.name, tt.wantName)
			}
			if !tt.prompt {
				return
			}
			if got.fallback != tt.fallback {
				t.Errorf("兜底 = %q，期望 %q", got.fallback, tt.fallback)
			}
			if got.mode != tt.mode {
				t.Errorf("mode = %v，期望 %v", got.mode, tt.mode)
			}
		})
	}
}

// TestSplitNameFlag 钉住 --name 的取值写法。
//
// 两条硬规则：取值必须走等号；不带取值时不许吞掉下一条。第二条尤其要紧——flag 包
// 自己的规则是"取值参数一定吃掉后面那一项"，照那个规则 `--name --debug` 会把
// --debug 当成名字，界面就再也调不出 debug 日志了。
func TestSplitNameFlag(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    []string
		given   string
		present bool
		wantErr bool
	}{
		{name: "不带取值", args: []string{"--name"}, present: true},
		{name: "等号写法", args: []string{"--name=bob"}, given: "bob", present: true},
		{name: "单横线也认", args: []string{"-name=bob"}, given: "bob", present: true},
		{name: "等号后为空", args: []string{"--name="}, present: true},
		{name: "后面跟着别的参数时不吃掉它", args: []string{"--name", "--debug"}, want: []string{"--debug"}, present: true},
		{name: "夹在中间", args: []string{"--debug", "--name=bob", "--headless"}, want: []string{"--debug", "--headless"}, given: "bob", present: true},
		{name: "没写这个参数", args: []string{"--headless"}, want: []string{"--headless"}},
		{name: "重复出现以最后一次为准", args: []string{"--name=", "--name=bob"}, given: "bob", present: true},
		{name: "空格写法被拒", args: []string{"--name", "bob"}, wantErr: true},
		{name: "空格写法夹在中间也被拒", args: []string{"--debug", "--name", "bob"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rest, given, present, err := splitNameFlag(tt.args)
			if tt.wantErr {
				if err == nil {
					t.Fatal("空格写法应当报错")
				}
				return
			}
			if err != nil {
				t.Fatalf("splitNameFlag: %v", err)
			}
			if present != tt.present {
				t.Errorf("present = %v，期望 %v", present, tt.present)
			}
			if given != tt.given {
				t.Errorf("取值 = %q，期望 %q", given, tt.given)
			}
			if len(rest) != len(tt.want) {
				t.Fatalf("剩余参数 = %v，期望 %v", rest, tt.want)
			}
			for i := range rest {
				if rest[i] != tt.want[i] {
					t.Errorf("剩余参数 = %v，期望 %v", rest, tt.want)
					break
				}
			}
		})
	}
}

// TestParseFlagsAcceptsEveryFlag 验证四个开关都能解析到该去的地方。
func TestParseFlagsAcceptsEveryFlag(t *testing.T) {
	got, err := parseFlags([]string{"--name=bob", "--headless", "--debug", "--no-history"})
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	if got.name != "bob" {
		t.Errorf("name = %q，期望 bob", got.name)
	}
	if got.promptName {
		t.Error("带了取值就不该再要求提问")
	}
	if !got.headless || !got.debug || !got.noHistory {
		t.Errorf("三个布尔开关没有全部置位: %+v", got)
	}

	bare, err := parseFlags([]string{"--name"})
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	if !bare.promptName || bare.name != "" {
		t.Errorf("--name 不带值应当要求提问，得到 %+v", bare)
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

// TestParseFlagsRejectsStrayPositional 验证多出来的位置参数仍然被拒。
func TestParseFlagsRejectsStrayPositional(t *testing.T) {
	if _, err := parseFlags([]string{"--headless", "extra"}); err == nil {
		t.Error("多余的位置参数应当被拒绝")
	}
}

// TestParseFlagsSpaceSeparatedNameIsRejected 验证 `--name 名字` 这种空格写法
// 在 parseFlags 这一层就被挡住，并且给出的是"用等号写"的提示，而不是一句
// 让人摸不着头脑的"不认识的参数"。
func TestParseFlagsSpaceSeparatedNameIsRejected(t *testing.T) {
	_, err := parseFlags([]string{"--name", "bob"})
	if err == nil {
		t.Fatal("空格写法应当被拒绝")
	}
	if !strings.Contains(err.Error(), "--name=bob") {
		t.Errorf("错误信息里应当示范等号写法，得到 %q", err)
	}
}
