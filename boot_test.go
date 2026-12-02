package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// TestBootOutPrintsLinesWithoutDelay 验证非交互模式下内容照打、但完全不等待。
//
// 管道与服务里要的是把活干完，不是看动画。这里用一个远大于总停顿的上界来断言：
// 十一行乘上每行延迟早就超了。
func TestBootOutPrintsLinesWithoutDelay(t *testing.T) {
	var buf bytes.Buffer
	b := newBootOut(&buf, false)

	start := time.Now()
	b.banner()
	for i := 0; i < 11; i++ {
		b.line("构建信息", "windows/amd64")
	}
	b.pause()
	elapsed := time.Since(start)

	if elapsed > 50*time.Millisecond {
		t.Errorf("非交互模式花了 %v，应当几乎不花时间", elapsed)
	}
	if got := strings.Count(buf.String(), "›"); got != 11 {
		t.Errorf("打了 %d 行，期望 11 行", got)
	}
}

// TestBootOutLineFormat 验证行的形状：前缀、标签、分隔符、值。
func TestBootOutLineFormat(t *testing.T) {
	var buf bytes.Buffer
	b := newBootOut(&buf, false)

	b.line("监听端口", "9000（IPv4 + IPv6）")

	want := "  › 监听端口 · 9000（IPv4 + IPv6）\n"
	if got := buf.String(); got != want {
		t.Errorf("输出是 %q，期望 %q", got, want)
	}
}

// TestBootOutBannerAndNote 验证标题与说明行的形状。
func TestBootOutBannerAndNote(t *testing.T) {
	var buf bytes.Buffer
	b := newBootOut(&buf, false)

	b.banner()
	b.note("正在启动发现层与消息服务…")

	got := buf.String()
	if !strings.Contains(got, "GHostNet") {
		t.Errorf("标题里应当有产品名：%q", got)
	}
	if !strings.Contains(got, "\n  正在启动发现层与消息服务…\n") {
		t.Errorf("说明行的缩进不对：%q", got)
	}
}

// TestBootOutPacesWhenInteractive 验证终端模式下每行之间确实停顿。
func TestBootOutPacesWhenInteractive(t *testing.T) {
	var buf bytes.Buffer
	b := newBootOut(&buf, true)

	start := time.Now()
	b.line("构建信息", "windows/amd64")
	elapsed := time.Since(start)

	if elapsed < bootLineDelay {
		t.Errorf("只花了 %v，应当至少停 %v", elapsed, bootLineDelay)
	}
}

// TestBuildDesc 验证构建描述里带上了平台。
//
// 提交号取决于构建环境，不能硬断言；但平台一定在，否则这一行就失去意义了。
func TestBuildDesc(t *testing.T) {
	got := buildDesc()
	if got == "" {
		t.Fatal("构建描述不该为空")
	}
	if !strings.Contains(got, "/") {
		t.Errorf("构建描述里应当有 OS/ARCH：%q", got)
	}
}
