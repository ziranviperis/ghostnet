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

// usageText 是 --help 的全文。
//
// 只有一条命令，所以这里不需要"子命令列表"：第一行就是唯一的用法，后面是参数。
// 它写在参数解析旁边，加一个参数就得顺手改这里，两处挨着才不容易漏。
const usageText = `GHostNet —— 零配置的局域网 P2P 聊天工具

用法:
  ghostnet [--参数[=取值]]

第一次运行会问一次用户名，之后一律从配置读。改名用 --name。
端口也来自配置文件。

参数一律写成 --名字；带取值时用等号，例如 --name=alice，中间不留空格。

参数:
  --name[=名字]   重新设置用户名：带取值就直接用，不带取值就弹出来问
  --headless      强制行式 REPL（stdin 不是终端时会自动降级，无需手动指定）
  --debug         输出 Debug 级日志，包含每轮广播的细节
  --no-history    不把聊天记录与手动节点写入磁盘（连目录都不会创建）
`

// options 是命令行解析出来的开关。
type options struct {
	// name 是 --name 带着的值：直接用这个，不问。
	//
	// 界面里没有改名的地方，而管道、服务、脚本里也没有人能回答提问，所以给
	// 出一个不必提问的写法。这是 --name 的两种形态里"有值"的那一种。
	name string

	// promptName 是 --name 不带值：启动时重新问一次用户名。
	//
	// 名字存在配置文件里，而界面里没有改名的地方——不带这个开关，改名字的唯一
	// 办法是手动编辑 config.json。
	promptName bool

	// headless 强制使用行式 REPL。默认情况下 stdin 不是终端时也会自动降级，
	// 所以这个开关只在"在终端里、但想要行式交互"时才需要。
	headless bool

	// debug 把日志级别切到 Debug。
	debug bool

	// noHistory 关闭聊天记录与手动节点表的落盘。
	//
	// 默认开启：绝大多数人期望重启之后记录还在。关闭时连目录都不会被创建，
	// 因此不会留下任何痕迹。
	noHistory bool
}

// nameFlag 是那个"可以带取值、也可以不带取值"的参数名。
const nameFlag = "name"

// splitNameFlag 把 --name 从参数里拆出来，返回剩下的参数。
//
// 为什么要自己做这一步：flag 包只认两种参数——布尔开关自带真假，其余一律吃掉后面
// 那一项当取值。而 --name 要的是第三种：带取值就用取值，不带取值也不许吞掉下一条。
//
// 取值的写法因此被限定成等号，也就是 `--name=<名字>`。这不是洁癖：一旦允许
// `--name 名字` 这种空格写法，就没法只靠参数自身判断后面那一项到底是取值还是下一个
// 参数（`--name --debug` 会把 --debug 变成名字）。规定成等号之后，每个参数自身就
// 说明了自己有没有携带取值。
func splitNameFlag(args []string) (rest []string, given string, present bool, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]

		switch {
		case a == "--"+nameFlag || a == "-"+nameFlag:
			// 后面紧跟一个非参数项：这是空格写法，明确指出来让他改，而不是把它
			// 当成位置参数丢一句"不认识的参数"让他自己猜。
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				return nil, "", false, fmt.Errorf("--%s 的取值要用等号写，例如 --%s=%s",
					nameFlag, nameFlag, args[i+1])
			}
			present = true
			given = ""

		case strings.HasPrefix(a, "--"+nameFlag+"="), strings.HasPrefix(a, "-"+nameFlag+"="):
			present = true
			given = a[strings.IndexByte(a, '=')+1:]

		default:
			rest = append(rest, a)
		}
	}
	return rest, given, present, nil
}

// parseFlags 解析参数，并给 flag 包配上自己的用法说明。
func parseFlags(args []string) (options, error) {
	// -h / --help 自己处理，不走 flag 包：它以错误的形式回报帮助请求，而且会把
	// 用法说明写到 stderr。用户主动要看的帮助属于正常输出，应该留在 stdout。
	if wantsHelp(args) {
		fmt.Fprint(os.Stdout, usageText)
		return options{}, flag.ErrHelp
	}

	rest, given, present, err := splitNameFlag(args)
	if err != nil {
		return options{}, err
	}
	given = strings.TrimSpace(given)

	fs := flag.NewFlagSet("ghostnet", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usageText) }

	headless := fs.Bool("headless", false, "强制使用行式 REPL")
	debug := fs.Bool("debug", false, "输出 Debug 级日志")
	noHistory := fs.Bool("no-history", false, "不把聊天记录与手动节点写入磁盘")

	if err := fs.Parse(rest); err != nil {
		return options{}, err
	}
	if fs.NArg() > 0 {
		// 位置参数在过去是子命令。静默忽略只会让人以为它生效了。
		return options{}, fmt.Errorf("不认识的参数 %q（参数写成 --名字 或 --名字=取值，用法见 ghostnet --help）", fs.Arg(0))
	}

	return options{
		name: given,
		// 写了 --name 却没给值，才是"重新问一次"。只给空白也按没给处理。
		promptName: present && given == "",
		headless:   *headless,
		debug:      *debug,
		noHistory:  *noHistory,
	}, nil
}

// wantsHelp 判断参数里有没有 -h / --help。
//
// 只扫参数本身，不尝试解析：这里要回答的是"用户是不是在要帮助"，而不是"这些参数
// 合法吗"。参数里出现多个时以第一个为准，由 flag 包在后面负责报错。
func wantsHelp(args []string) bool {
	for _, a := range args {
		switch a {
		case "-h", "--help", "-help":
			return true
		}
	}
	return false
}

// run 是程序的唯一入口：先把「我是谁」弄清楚并落盘，再进界面。
//
// 整个过程在进入全屏界面之前把每一步打印在命令行上：配置从哪儿读、身份是新建还是
// 加载、加密套件是什么、端口与组播组是哪个。每一行都对应一件真的做过的事——把它们
// 一行一行地放出来是为了让人看清启动都干了什么，而不是为了看起来热闹。
//
// 这里刻意没有 --port：端口是固定值，正常情况下用户不需要知道它的存在。名字只在
// 第一次、或者显式带上 --name 时才有交互。
func run(args []string) error {
	opts, err := parseFlags(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			// -h / --help 是用户的正常请求，flag 包用它来中断解析。不是错误，
			// 不该打 ERROR 日志、也不该用非零码退出。
			return nil
		}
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
	d := decideName(cfg.Name, opts.name, opts.promptName)
	name := cfg.Name
	switch {
	case d.prompt:
		if d.mode == nameFirstRun {
			// 只说明"没设置"，具体问什么交给紧接着的提示行——否则同一个信息会出现三遍。
			boot.step("显示名称", "state", "未设置")
		} else {
			// 要重新问一次名字，没有终端就做不到。此时既不能沉默地保持原名（用户
			// 明确要求改名），也不能编一个名字出来，只能如实报错，并指一下另一条
			// 没有终端也能走的路。
			if !interactive {
				return errors.New("--name 不带取值时要重新询问用户名，而 stdin 不是终端；请写成 --name=<名字>，或直接改 config.json 里的 name")
			}
			boot.step("显示名称", "state", "重新设置")
		}

		fallback := d.fallback
		if fallback == "" {
			fallback = defaultName(id)
		}
		picked, err := askName(fallback, d.mode, interactive, os.Stdin)
		if err != nil {
			return err
		}
		name = picked
	case d.name != "":
		// 命令行直接给了名字：不问，也不猜，照写。
		boot.step("显示名称", "state", "命令行指定")
		name = d.name
	}
	if name != cfg.Name {
		changed = true
	}
	if len(name) > discovery.MaxNameLen {
		return fmt.Errorf("名字太长：%d 字节，上限 %d", len(name), discovery.MaxNameLen)
	}
	cfg.Name = name
	boot.step("显示名称", "name", cfg.Name)

	if cfg.Port == 0 {
		cfg.Port = config.DefaultPort
		changed = true
	}
	boot.step("监听端口", "port", cfg.Port, "dual_stack", true)
	boot.step("发现组播", "group", discovery.Group, "port", discovery.Port)
	boot.step("历史记录", "enabled", !opts.noHistory)

	// 落盘放在最后一步：前面任何一步失败都不会留下半个配置。
	if changed {
		if err := config.Save(dir, cfg); err != nil {
			return fmt.Errorf("保存配置: %w", err)
		}
		boot.step("配置已保存", "path", config.Path(dir))
	}

	boot.pause()
	slog.Info("正在启动发现层与消息服务")

	setLogLevel(opts.debug)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	sconf := serviceConfig{
		id:        id,
		name:      cfg.Name,
		port:      cfg.Port,
		headless:  opts.headless,
		noHistory: opts.noHistory,
	}
	if err := runService(ctx, sconf); err != nil {
		return fmt.Errorf("启动失败：%w（若提示端口被占用，可能已有一个 ghostnet 在运行）", err)
	}
	// 只有真正跑起来又正常收尾才走到这里。-h 之类在更早的分支就返回了，
	// 不该在帮助文本后面再补一句"已退出"。
	slog.Info("已退出")
	return nil
}

// nameMode 决定"直接回车"那句话用哪个动词。
type nameMode int

const (
	// nameFirstRun 是第一次设置：回车用默认值（主机名）。
	nameFirstRun nameMode = iota

	// nameReset 是 --name 触发的重新设置：回车保持当前的名字。
	//
	// 两种情况的兜底完全不同，所以不能不区分：第一次没有"当前值"可言，
	// 重新设置时当前值恰恰是最该被保留的那一个。
	nameReset
)

// nameDecision 描述这次启动对名字做了什么：问一次、直接采用，还是什么都不做。
type nameDecision struct {
	prompt   bool     // 要弹设置用户名的对话
	mode     nameMode // 对话的兜底语义
	fallback string   // 空表示还没有名字，由调用方补上主机名
	name     string   // 非空表示命令行直接给了名字，不问
}

// decideName 决定这次启动怎么处理展示名。
//
// 顺序是有讲究的：命令行给了值就直接用——管道、服务、脚本里没有人能回答提问，
// 而这也是它们唯一的改名途径；还没名字则必须问；再下来 --name 不带值表示重新问
// 一次；剩下的情况什么都不做，沿用配置文件里的名字。
func decideName(current, given string, reask bool) nameDecision {
	switch {
	case given != "":
		return nameDecision{name: given}
	case current == "":
		// 带上 --name 也没有额外效果：问名字这件事本来就要发生。
		return nameDecision{prompt: true, mode: nameFirstRun}
	case reask:
		return nameDecision{prompt: true, mode: nameReset, fallback: current}
	default:
		return nameDecision{}
	}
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

// defaultName 返回首次运行时提供的默认名字：主机名，取不到时退回身份 ID 的短形式。
func defaultName(id *identity.Identity) string {
	if host, err := os.Hostname(); err == nil && host != "" {
		return host
	}
	return identity.ShortID(id.ID())
}

// askName 问一次展示名。
//
// interactive 为 false 时直接返回兜底值：跑在管道、服务或脚本里时没有人能回答这个
// 问题，卡在那里等输入比用一个默认值糟糕得多。（--name 那条路径不会走到这里：
// 它在调用前就拒绝了没有终端的情形。）
//
// 是否可交互、从哪儿读都从参数进来而不是在里面摸全局 stdin——否则这个函数就没法
// 在测试里覆盖到两条分支（测试进程的 stdin 未必不是终端）。
func askName(fallback string, mode nameMode, interactive bool, r io.Reader) (string, error) {
	if !interactive {
		// 不在这里打日志：启动序列里的"显示名称"那一行已经把这个兜底交代清楚了，
		// 中间插一条结构化日志只会把整个输出打断。
		return fallback, nil
	}

	if mode == nameReset {
		fmt.Fprintf(os.Stderr, "请输入用户名（直接回车保持 %q）: ", fallback)
	} else {
		fmt.Fprintf(os.Stderr, "请输入用户名（直接回车使用 %q）: ", fallback)
	}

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
