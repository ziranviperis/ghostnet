package main

import (
	"log/slog"
	"os"
)

// setupLogging 初始化全局日志：输出到 stderr，文本格式，级别为 Debug。
func setupLogging() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	})))
}
