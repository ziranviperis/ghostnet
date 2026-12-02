package main

import (
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
	"time"
)

const (
	// bootLineDelay 是启动序列每行之间的停顿。
	bootLineDelay = 110 * time.Millisecond
	// bootFinalPause 是进入界面前最后那一下，比普通行慢一点，给人一个"要进界面了"的预期。
	bootFinalPause = 320 * time.Millisecond
)

// bootOut 打印启动序列：一行一行地出，每行之间停一下。
//
// 节奏只在终端上生效。管道、服务和脚本里要的是把活干完而不是看动画——那边内容照打，
// 但一口气打完，不留任何延迟。
type bootOut struct {
	w       io.Writer
	delayed bool
}

// newBootOut 构造一个启动输出。interactive 决定要不要节奏。
func newBootOut(w io.Writer, interactive bool) *bootOut {
	return &bootOut{w: w, delayed: interactive}
}

// banner 打印标题。
func (b *bootOut) banner() {
	fmt.Fprintln(b.w)
	fmt.Fprintln(b.w, "  ◆ GHostNet · 局域网端到端加密聊天")
	fmt.Fprintln(b.w)
}

// line 打印一条「标签 · 值」。
//
// 标签统一取四个汉字宽，所以不用做任何列宽计算就能对齐——汉字是标准双宽字符，
// 而按字符数补空格会在混合宽度下算错。
func (b *bootOut) line(label, value string) {
	fmt.Fprintf(b.w, "  › %s · %s\n", label, value)
	b.wait()
}

// note 打印一行没有标签的说明。
func (b *bootOut) note(text string) {
	fmt.Fprintln(b.w, "  "+text)
}

// pause 在进入下一段之前多停一下。
func (b *bootOut) pause() {
	if !b.delayed {
		return
	}
	time.Sleep(bootFinalPause)
}

// wait 是每行之间的停顿。
func (b *bootOut) wait() {
	if !b.delayed {
		return
	}
	time.Sleep(bootLineDelay)
}

// buildDesc 返回构建标识与平台，例如 "1fbd42d · windows/amd64"。
//
// 提交号取自 Go 在构建时自动注入的 VCS 信息（在 git 仓库里构建就有）。没有它就退回
// 纯平台描述——编一个版本号出来只会让人在报 bug 时说错自己跑的是哪个版本。
func buildDesc() string {
	platform := runtime.GOOS + "/" + runtime.GOARCH

	info, ok := debug.ReadBuildInfo()
	if !ok {
		return platform
	}

	var rev string
	dirty := false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			if len(s.Value) >= 7 {
				rev = s.Value[:7]
			}
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return platform
	}
	if dirty {
		rev += "+dirty"
	}
	return rev + " · " + platform
}
