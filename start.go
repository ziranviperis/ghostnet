package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/ziranviperis/ghostnet/internal/config"
	"github.com/ziranviperis/ghostnet/internal/discovery"
	"github.com/ziranviperis/ghostnet/internal/identity"
)

// runStart 是 start 子命令的实现：先把「我是谁」弄清楚并落盘，再进界面。
//
// 所有日志都发生在全屏界面接管终端之前，所以会直接出现在命令行上——用户能看见身份
// 是不是新建的、配置从哪儿读的、用的什么端口。
//
// 这里刻意没有 --port：端口是固定值，正常情况下用户不需要知道它的存在。名字也只
// 在第一次（或显式 --name）时才有交互。
func runStart(args []string) error {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	name := fs.String("name", "", "修改展示名并写入配置")
	debug := fs.Bool("debug", false, "输出 Debug 级日志，包含每轮广播的噪音")
	headless := fs.Bool("headless", false, "强制使用行式 REPL（stdin 非终端时会自动降级）")
	noHistory := fs.Bool("no-history", false, "不把聊天记录与手动节点写入磁盘")

	if err := fs.Parse(args); err != nil {
		return err
	}

	dir, err := identity.ConfigDir()
	if err != nil {
		return fmt.Errorf("定位配置目录: %w", err)
	}
	slog.Info("配置目录", "path", dir)

	id, created, err := ensureIdentity(dir)
	if err != nil {
		return err
	}
	if created {
		slog.Info("身份已生成", "id", id.ID())
	} else {
		slog.Info("身份已加载", "id", id.ID())
	}

	cfg, found, err := config.Load(dir)
	if err != nil {
		return err
	}
	if !found {
		slog.Info("配置不存在，将创建", "path", config.Path(dir))
	}

	changed := !found
	if cfg.Name == "" {
		picked, err := askName(defaultName(id), stdinIsTTY(), os.Stdin)
		if err != nil {
			return err
		}
		cfg.Name = picked
		changed = true
	}
	if *name != "" && *name != cfg.Name {
		if len(*name) > discovery.MaxNameLen {
			return fmt.Errorf("名字太长：%d 字节，上限 %d", len(*name), discovery.MaxNameLen)
		}
		cfg.Name = strings.TrimSpace(*name)
		changed = true
	}
	if cfg.Port == 0 {
		cfg.Port = config.DefaultPort
		changed = true
	}

	if changed {
		if err := config.Save(dir, cfg); err != nil {
			return fmt.Errorf("保存配置: %w", err)
		}
		slog.Info("配置已保存", "path", config.Path(dir), "name", cfg.Name, "port", cfg.Port)
	}

	setLogLevel(*debug)
	slog.Info("准备启动", "name", cfg.Name, "port", cfg.Port, "history", !*noHistory)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	dconf := daemonConfig{
		id:        id,
		name:      cfg.Name,
		port:      cfg.Port,
		headless:  *headless,
		debug:     *debug,
		noHistory: *noHistory,
	}
	if err := runDaemon(ctx, dconf); err != nil {
		return fmt.Errorf("启动失败：%w（若提示端口被占用，可能已有一个 ghostnet 在运行）", err)
	}
	return nil
}

// ensureIdentity 读取身份，没有就新建。第二个返回值表示这次是不是新建的。
//
// 先 stat 再 LoadOrCreate，是因为后者不区分「新建」和「读取」，而首次启动产生了一个
// 新身份是用户最该被告知的一件事——那决定了他对端的节点列表会认成谁。
func ensureIdentity(dir string) (*identity.Identity, bool, error) {
	_, statErr := os.Stat(filepath.Join(dir, identity.KeyFileName))
	existed := statErr == nil

	id, err := identity.LoadOrCreate()
	if err != nil {
		return nil, false, fmt.Errorf("加载或生成身份: %w", err)
	}
	return id, !existed, nil
}

// askName 问一次展示名。
//
// interactive 为 false 时直接返回默认值：跑在管道、服务或脚本里时没有人能回答这个
// 问题，卡在那里等输入比用一个默认值糟糕得多。
//
// 是否可交互、从哪儿读都从参数进来而不是在里面摸全局 stdin——否则这个函数就没法
// 在测试里覆盖到两条分支（测试进程的 stdin 未必不是终端）。
func askName(fallback string, interactive bool, r io.Reader) (string, error) {
	if !interactive {
		slog.Info("没有终端可交互，使用默认名字", "name", fallback)
		return fallback, nil
	}

	fmt.Fprintf(os.Stderr, "请输入用户名（直接回车使用 %q）: ", fallback)

	line, err := readLine(r)
	if err != nil {
		return "", fmt.Errorf("读取用户名: %w", err)
	}
	name := strings.TrimSpace(line)
	if name == "" {
		name = fallback
	}
	if len(name) > discovery.MaxNameLen {
		return "", fmt.Errorf("名字太长：%d 字节，上限 %d", len(name), discovery.MaxNameLen)
	}
	return name, nil
}

// readLine 一次只读一个字节地取一行。
//
// 不能用 bufio.Reader：它会把换行之后的多余字节一起读进缓冲区，而那些字节接下来要
// 由 REPL 从同一个 stdin 读——被吃掉就等于用户输入凭空消失了。
func readLine(r io.Reader) (string, error) {
	var b strings.Builder
	buf := make([]byte, 1)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			switch buf[0] {
			case '\n':
				return b.String(), nil
			case '\r':
				// Windows 终端的换行是 \r\n，只认 \n 就够，\r 丢掉。
			default:
				b.WriteByte(buf[0])
			}
		}
		if err != nil {
			if b.Len() > 0 && errors.Is(err, io.EOF) {
				return b.String(), nil
			}
			return "", err
		}
	}
}
