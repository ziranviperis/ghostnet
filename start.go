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
// 整个过程在进入全屏界面之前把每一步打印在命令行上：配置从哪儿读、身份是新建还是
// 加载、加密套件是什么、端口与组播组是哪个。每一行都对应一件真的做过的事——把它们
// 一行一行地放出来是为了让人看清启动都干了什么，而不是为了看起来热闹。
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

	interactive := stdinIsTTY()
	boot := newBootLog(interactive)

	commit, platform := buildInfo()
	banner := []any{"platform", platform}
	if commit != "" {
		banner = append(banner, "commit", commit)
	}
	boot.step("启动 GHostNet", banner...)

	dir, err := identity.ConfigDir()
	if err != nil {
		return fmt.Errorf("定位配置目录: %w", err)
	}
	boot.step("配置目录", "path", dir)

	id, created, err := ensureIdentity(dir)
	if err != nil {
		return err
	}
	state := "已加载"
	if created {
		state = "新建"
	}
	boot.step("身份密钥", "algo", "Ed25519", "state", state, "id", identity.ShortID(id.ID()))
	boot.step("加密套件", "kex", "X25519", "aead", "AES-256-GCM", "sig", "Ed25519")

	cfg, found, err := config.Load(dir)
	if err != nil {
		return err
	}
	if found {
		boot.step("配置文件", "path", config.Path(dir))
	} else {
		boot.step("配置文件", "path", config.Path(dir), "state", "未找到，将创建")
	}

	changed := !found
	if cfg.Name == "" {
		// 只说明"没设置"，具体问什么交给紧接着的提示行——否则同一个信息会出现三遍。
		boot.step("显示名称", "state", "未设置")
		picked, err := askName(defaultName(id), interactive, os.Stdin)
		if err != nil {
			return err
		}
		cfg.Name = picked
		changed = true
	}
	if *name != "" && strings.TrimSpace(*name) != cfg.Name {
		if len(*name) > discovery.MaxNameLen {
			return fmt.Errorf("名字太长：%d 字节，上限 %d", len(*name), discovery.MaxNameLen)
		}
		cfg.Name = strings.TrimSpace(*name)
		changed = true
	}
	boot.step("显示名称", "name", cfg.Name)

	if cfg.Port == 0 {
		cfg.Port = config.DefaultPort
		changed = true
	}
	boot.step("监听端口", "port", cfg.Port, "dual_stack", true)
	boot.step("发现组播", "group", discovery.Group, "port", discovery.Port)
	boot.step("历史记录", "enabled", !*noHistory)

	// 落盘放在最后一步：前面任何一步失败都不会留下半个配置。
	if changed {
		if err := config.Save(dir, cfg); err != nil {
			return fmt.Errorf("保存配置: %w", err)
		}
		boot.step("配置已保存", "path", config.Path(dir))
	}

	boot.pause()
	slog.Info("正在启动发现层与消息服务")

	setLogLevel(*debug)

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
		// 不在这里打日志：启动序列里的"显示名称"那一行已经把这个默认值交代清楚了，
		// 中间插一条结构化日志只会把整个输出打断。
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
