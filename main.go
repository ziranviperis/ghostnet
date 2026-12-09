package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ziranviperis/ghostnet/internal/beacon"
	"github.com/ziranviperis/ghostnet/internal/discovery"
	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/protocol"
	"github.com/ziranviperis/ghostnet/internal/transport"
	"github.com/ziranviperis/ghostnet/internal/tui"
)

// serviceConfig 是一次运行的参数：身份、展示名、端口，以及三个开关。
//
// 它由 cli.go 在读完配置之后装好，此后本文件不再关心配置是从哪儿来的。
type serviceConfig struct {
	id   *identity.Identity
	name string
	port uint16

	// headless 强制使用行式 REPL。默认情况下，stdin 不是终端时也会自动降级，
	// 所以这个开关只在"终端里但想要行式交互"时才需要。
	headless bool

	// noHistory 关闭聊天记录与手动节点表的落盘。
	//
	// 默认开启：绝大多数人期望重启之后记录还在。关闭时连目录都不会被创建，
	// 因此不会留下任何痕迹。
	noHistory bool
}

// runService 启动发现层、TCP 监听与命令行交互，阻塞直到 ctx 被取消或任一层出错。
//
// 收尾顺序：ctx 取消后先停监听（不再接新连接、关闭已建立的连接），再等发现层
// 把 socket 关干净，最后等全屏界面恢复完终端状态才返回。REPL 的 stdin 读无法
// 取消，是这里唯一不等待的 goroutine——它随进程结束一起消失。
func runService(ctx context.Context, cfg serviceConfig) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// 空主机走双栈：Go 在支持的平台上绑一个 IPv6 socket 并关掉 V6ONLY，同一个端口
	// 同时接受 IPv4 与 IPv6。写死 0.0.0.0 会把入站锁死在 IPv4 上。
	listenAddr := net.JoinHostPort("", strconv.Itoa(int(cfg.port)))
	ln, err := transport.Listen(transport.Endpoint{Network: transport.NetworkTCP, Addr: listenAddr})
	if err != nil {
		return err
	}

	store := peer.NewStore()
	ann := discovery.NewAnnounce(cfg.id, cfg.name, cfg.port)

	// 落盘：启用时打开存储并恢复手动节点，关闭时连目录都不碰。
	// 任何一步失败都只降级成"这次不记录"，不阻止服务启动。
	hist := openHistory(cfg.noHistory, store)

	// 决定交互方式。stdin 不是终端时（管道喂命令、重定向输出、跑在服务里）
	// 全屏界面无法工作，必须降级到行式 REPL。
	headless := cfg.headless || !stdinIsTTY()
	slog.Info("ui ready", "headless", headless, "forced", cfg.headless)

	// 出站发送只有一份实现，两个前端共用同一个函数值。这里构造一次而不是各处
	// 现造：加密握手、手动连接都只改 sender 一处，而 sender 现在带上了每个
	// 地址的失败记录——每条消息现造一个的话，失败冷却永远不会生效。
	// 拿不到网卡只影响"对端能不能反过来连我们"，不该阻止启动：发现层自己还会
	// 再枚举一次，那一次失败会让它报出更有意义的信息。
	ifaces, err := discovery.LocalInterfaces()
	if err != nil {
		slog.Warn("cannot enumerate interfaces for local profile", "err", err)
	}
	v6, err := discovery.LocalIPv6()
	if err != nil {
		slog.Warn("cannot enumerate IPv6 addresses for local profile", "err", err)
	}
	local := localProfile(cfg.name, cfg.port, ifaces, v6)

	// 出站消息成功之后记两笔：最后一次说话时间，以及（若启用）聊天记录。
	// 包在 sender 外面而不是散在各前端，两个前端就都覆盖到了。
	//
	// 询问必须用同一个 sender，而不是另造一个：地址选择、身份校验、失败冷却都和
	// 真投递共用一份状态，所以"问通了"确实意味着"现在发得出去"；分成两个实例的
	// 话，刚被询问判死的地址还会被下一条消息重新撞一遍。
	out := newSender(cfg.id, local)
	baseSend := out.Send
	baseProbe := out.Probe
	sendFn := func(to peer.Peer, body string) (peer.Reach, peer.Failure, error) {
		reach, kind, err := baseSend(to, body)
		if err == nil {
			store.MarkSpoke(to.ID, time.Now())
			if hist != nil {
				hist.appendOutbound(to.ID, body)
			}
		}
		return reach, kind, err
	}

	// 手动连接成功后立刻把节点表落盘，否则要等到进程退出才生效。
	baseConnect := connector{me: cfg.id, store: store, local: local}.Connect
	connectFn := baseConnect
	if hist != nil {
		connectFn = func(addr string) (peer.Peer, error) {
			p, err := baseConnect(addr)
			if err == nil {
				hist.savePeers(store)
			}
			return p, err
		}
	}

	// 入站消息的唯一入口：先记历史，再交给前端。两个前端都挂在它后面，
	// 新增前端时不会漏记。
	inbox := make(chan tui.IncomingMsg, inboxSize)
	var deliver msgHandler
	if headless {
		r := &repl{store: store, me: cfg.id, quit: cancel, sendFn: sendFn, connect: connectFn}
		deliver = r.onMessage
		go r.watchPeers(ctx)
		go r.run()
	} else {
		deliver = func(r peer.Reach, m protocol.Message) {
			select {
			case inbox <- tui.IncomingMsg{FromID: m.From, Body: m.Body, Reach: r}:
			default:
				// 界面处理不过来时丢消息，而不是反压网络层——让 UI 拖住网络层，
				// 会把整条连接甚至整轮发现的处理一起卡死。
			}
		}
	}

	srv := newServer(ln, cfg.id, local, nil)
	// 行式界面没有接管终端，也就没有需要收尾的终端状态，uiDone 保持 nil，
	// 收尾时跳过等待。
	var uiDone <-chan struct{}
	if !headless {
		uiDone = startTUI(ctx, cancel, cfg, store, inbox, uiDeps{
			send:    sendFn,
			probe:   baseProbe,
			connect: connectFn,
			history: historyLoader(hist),
		})
	}

	srv.onMsg = func(r peer.Reach, m protocol.Message) {
		// 收到即算「说过话」：这条消息真的到了，比任何探测都硬。
		store.MarkSpoke(m.From, time.Now())
		if hist != nil {
			hist.appendInbound(m.From, m.Body)
		}
		deliver(r, m)
	}

	slog.Info("service started",
		"id", ann.ID,
		"name", ann.Name,
		"port", ann.Port,
		"group", discovery.Group,
		"group_port", discovery.Port,
		"listen", listenAddr,
	)

	// beaconErr 由发送方关闭，因此可以安全地读多次：第一次拿到真实结果，
	// 之后再读得到的是关闭通道的零值 nil，不会阻塞。
	beaconErr := make(chan error, 1)
	go func() {
		defer close(beaconErr)
		beaconErr <- beacon.Run(ctx, beacon.Config{Announce: ann, Store: store})
	}()

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.serve() }()

	var runErr error
	select {
	case err := <-beaconErr:
		if err != nil {
			runErr = fmt.Errorf("beacon: %w", err)
		}
		cancel()
	case err := <-serveErr:
		if err != nil {
			runErr = fmt.Errorf("listen: %w", err)
		}
		cancel()
	case <-ctx.Done():
		cancel()
	}

	srv.shutdown()

	if err := <-beaconErr; err != nil && runErr == nil {
		runErr = fmt.Errorf("beacon: %w", err)
	}

	// 退出前把手动添加的节点落盘。放在界面收尾之前：界面退出意味着用户已经
	// 结束这次会话，此刻的节点表就是他要保留下来的那份。
	if hist != nil {
		hist.savePeers(store)
	}

	// 等全屏界面把终端还回来再返回。它退出时要离开备用屏、并把 termios 从
	// raw 模式恢复；main 一返回进程就消失，来不及的部分会把终端留在 raw 模式
	// （回车不出新行、输入不回显）。
	//
	// ctx 已经在上面每个分支里取消过，界面的 watcher 必定会调用 prog.Quit()，
	// 所以这里等得到；超时只是兜底，宁可带着坏终端退出也不能卡死在收尾上。
	if uiDone != nil {
		select {
		case <-uiDone:
		case <-time.After(uiShutdownTimeout):
			slog.Warn("tui did not exit in time, terminal state may be left dirty")
		}
	}

	return runErr
}

// uiShutdownTimeout 是收尾时等待全屏界面退出（含终端恢复）的上限。
const uiShutdownTimeout = 5 * time.Second

// inboxSize 是入站消息在交给界面之前的缓冲区长度。
const inboxSize = 64

// uiDeps 是网络层交给界面的一组依赖。
//
// 打包传递是因为它们会一起增长：发送、手动连接、读历史，将来还会有档案与已验证状态。
type uiDeps struct {
	send    func(peer.Peer, string) (peer.Reach, peer.Failure, error)
	probe   func(peer.Peer) error
	connect func(string) (peer.Peer, error)
	history func(string) []tui.HistoryEntry // nil 表示不读历史
}

// startTUI 启动全屏界面。它在后台运行，界面退出即视为请求整体停止。
//
// inbox 由调用方建好并负责往里投递——入站消息的落盘与分发都在 runService 一处完成，
// 界面只是消费者。ui 是网络层注入的依赖：界面因此既不拨号、也不握过手，更不需要
// 知道自己接的是不是 TCP。
//
// 返回的通道在界面完全退出、终端状态恢复之后关闭；调用方必须等到它关闭才能返回，
// 进程一旦结束，界面没做完的终端恢复就再也没有机会执行了。
func startTUI(ctx context.Context, cancel context.CancelFunc, cfg serviceConfig, store *peer.Store, inbox <-chan tui.IncomingMsg, ui uiDeps) <-chan struct{} {
	// 全屏界面独占终端，日志必须先离开 stderr：一行日志就足以让输入行错位。
	restore := redirectLogsToConfigFile()

	model := tui.New(tui.Deps{
		SelfID:   cfg.id.ID(),
		SelfName: cfg.name,
		Port:     cfg.port,
		Store:    store,
		Inbox:    inbox,
		Quit:     cancel,
		Send:     ui.send,
		Probe:    ui.probe,
		Connect:  ui.connect,
		History:  ui.history,
	})
	prog := tea.NewProgram(model, tea.WithAltScreen())

	done := make(chan struct{})

	go func() {
		<-ctx.Done()
		prog.Quit()
	}()

	go func() {
		// 无论界面是正常退出还是报错，都要让等待方知道终端已经交还。
		defer close(done)

		_, err := prog.Run()
		// 错误要在 restore 之前记：restore 之后日志回到 stderr，而那一刻
		// 终端往往还在备用屏里，这条错误既看不到、也留不进日志文件。
		if err != nil {
			slog.Error("tui exited", "err", err)
		}
		// 界面已退出，把日志还给 stderr，避免继续往已关闭的文件里写。
		restore()
		cancel()
	}()

	return done
}

// redirectLogsToConfigFile 把日志改写到配置目录下的文件，返回还原函数。
//
// 定位不到目录或打不开文件时退化为"保持在 stderr"：界面可能因此被打乱，但
// 总比因为日志问题根本起不来要好。
func redirectLogsToConfigFile() func() {
	dir, err := identity.ConfigDir()
	if err != nil {
		slog.Warn("cannot locate config dir, logs stay on stderr", "err", err)
		return func() {}
	}

	restore, err := redirectLogs(filepath.Join(dir, "ghostnet.log"))
	if err != nil {
		slog.Warn("cannot open log file, logs stay on stderr", "err", err)
		return func() {}
	}
	return restore
}

// main 程序入口：初始化日志，然后交给 run。
func main() {
	setupLogging()

	if err := run(os.Args[1:]); err != nil {
		slog.Error("启动失败", "err", err)
		os.Exit(1)
	}
}
