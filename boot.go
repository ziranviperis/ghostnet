package main

import (
	"log/slog"
	"runtime"
	"runtime/debug"
	"time"
)

const (
	// bootStepDelay 是启动时每一条日志之间的停顿。
	bootStepDelay = 110 * time.Millisecond
	// bootFinalPause 是进入界面前最后那一下，比普通行慢一点。
	// 它不是日志，所以只单纯等待。
	bootFinalPause = 320 * time.Millisecond
)

// bootLog 是启动阶段的日志输出。
//
// 内容仍然走 slog —— 也就是和其余日志完全一样的 `level=… msg=… key=value` 格式，
// 只是**一条一条地出**，每条之间停一下，让人看得清启动都做了什么，而不是一屏字
// 一起滚过去。
//
// 节奏只在终端上生效。管道、服务和脚本里没人看动画，那边一口气打完。
type bootLog struct {
	delayed bool
}

// newBootLog 构造启动日志。interactive 决定要不要节奏。
func newBootLog(interactive bool) *bootLog {
	return &bootLog{delayed: interactive}
}

// step 记一条日志，然后停一下。
func (b *bootLog) step(msg string, args ...any) {
	slog.Info(msg, args...)
	b.wait()
}

// pause 在进入下一段之前多停一下。
func (b *bootLog) pause() {
	if !b.delayed {
		return
	}
	time.Sleep(bootFinalPause)
}

// wait 是每条日志之间的停顿。
func (b *bootLog) wait() {
	if !b.delayed {
		return
	}
	time.Sleep(bootStepDelay)
}

// buildInfo 返回构建标识与平台。
//
// 提交号取自 Go 在构建时自动注入的 VCS 信息（在 git 仓库里构建就有），没有时返回空串
// ——编一个版本号出来只会让人在报 bug 时说错自己跑的是哪个构建。
func buildInfo() (commit, platform string) {
	platform = runtime.GOOS + "/" + runtime.GOARCH

	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", platform
	}

	dirty := false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			if len(s.Value) >= 7 {
				commit = s.Value[:7]
			}
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if commit != "" && dirty {
		commit += "+dirty"
	}
	return commit, platform
}
