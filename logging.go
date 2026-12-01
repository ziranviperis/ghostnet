package main

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
)

// logLevel 是全局日志级别，零值即 LevelInfo。
//
// 用 LevelVar 而不是直接写死级别，是因为级别需要在启动后调整：命令行参数要能开
// Debug，将来交互界面里也要能随时切换。LevelVar 是并发安全的。
var logLevel slog.LevelVar

// setupLogging 初始化全局日志：输出到 stderr，文本格式，级别由 logLevel 决定。
//
// 默认 Info：Debug 级别的消息里有大量"每轮广播都刷一遍"的噪音（例如每 3 秒一条的
// peer seen），默认打开会把终端刷满，反而看不见真正重要的事件。
func setupLogging() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: &logLevel,
	})))
}

// setLogLevel 切换日志级别：debug 为真开 Debug，否则回到 Info。
func setLogLevel(debug bool) {
	if debug {
		logLevel.Set(slog.LevelDebug)
		return
	}
	logLevel.Set(slog.LevelInfo)
}

// redirectLogs 把日志改为追加写入 path，返回还原函数。
//
// 全屏界面独占终端，任何写到 stderr 的日志都会在画面上撕开一道口子——这不是美观
// 问题，是可用性问题：一行日志足以让输入行错位、让按键落到错误的位置。所以进入
// TUI 之前必须把日志挪进文件。
func redirectLogs(path string) (restore func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("mkdir for log file: %w", err)
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log file %s: %w", path, err)
	}

	slog.SetDefault(slog.New(slog.NewTextHandler(f, &slog.HandlerOptions{
		Level: &logLevel,
	})))

	return func() {
		_ = f.Close()
		setupLogging() // 还原到 stderr，免得之后写日志写进已关闭的文件
	}, nil
}
