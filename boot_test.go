package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// captureLogs 把全局 slog 临时接到一个缓冲区上，返回读取函数。
func captureLogs(t *testing.T) func() string {
	t.Helper()

	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	return buf.String
}

// TestBootLogStepKeepsStructuredFormat 验证启动输出仍然是标准的日志行。
//
// 这一条是这次调整的核心：节奏可以变，格式必须还是 `level=… msg=… key=value`，
// 和其余日志完全一致，而不是另起一套花哨的排版。
func TestBootLogStepKeepsStructuredFormat(t *testing.T) {
	got := captureLogs(t)

	newBootLog(false).step("监听端口", "port", 9000, "dual_stack", true)

	line := got()
	for _, want := range []string{"level=INFO", `msg=监听端口`, "port=9000", "dual_stack=true", "time="} {
		if !strings.Contains(line, want) {
			t.Errorf("日志行里缺少 %q：%s", want, line)
		}
	}
}

// TestBootLogDoesNotDelayWhenNotInteractive 验证非交互模式下几乎不花时间。
//
// 管道与服务里要的是把活干完，不是看动画。
func TestBootLogDoesNotDelayWhenNotInteractive(t *testing.T) {
	_ = captureLogs(t)
	b := newBootLog(false)

	start := time.Now()
	for i := 0; i < 10; i++ {
		b.step("测试")
	}
	b.pause()
	elapsed := time.Since(start)

	if elapsed > 50*time.Millisecond {
		t.Errorf("非交互模式花了 %v，应当几乎不花时间", elapsed)
	}
}

// TestBootLogPacesWhenInteractive 验证终端模式下每一步之间确实停顿。
func TestBootLogPacesWhenInteractive(t *testing.T) {
	_ = captureLogs(t)
	b := newBootLog(true)

	start := time.Now()
	b.step("测试")
	elapsed := time.Since(start)

	if elapsed < bootStepDelay {
		t.Errorf("只花了 %v，应当至少停 %v", elapsed, bootStepDelay)
	}
}

// TestBuildInfo 验证构建描述里带上了平台。
//
// 提交号取决于构建环境，不能硬断言；平台一定在，否则这一行就没有意义。
func TestBuildInfo(t *testing.T) {
	commit, platform := buildInfo()

	if !strings.Contains(platform, "/") {
		t.Errorf("平台是 %q，期望 OS/ARCH 形式", platform)
	}
	if commit != "" && len(commit) < 7 {
		t.Errorf("提交号是 %q，看起来不完整", commit)
	}
}
