package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ziranviperis/ghostnet/internal/beacon"
	"github.com/ziranviperis/ghostnet/internal/discovery"
	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/protocol"
	"github.com/ziranviperis/ghostnet/internal/secure"
	"github.com/ziranviperis/ghostnet/internal/transport"
	"github.com/ziranviperis/ghostnet/internal/tui"
)

const defaultAddr = "127.0.0.1:9000"

// defaultPort 是 daemon 默认广播并监听的端口，必须与 defaultAddr 里的端口一致。
const defaultPort = 9000

// ListenOn 在 addr 上监听 TCP，对每条连接先完成握手再接收消息，直到 listener
// 被关闭。它是 listen 子命令的实现，也是"只用 TCP、不跑发现层"时的最小服务端。
func ListenOn(id *identity.Identity, addr string) error {
	ln, err := transport.Listen(transport.Endpoint{Network: transport.NetworkTCP, Addr: addr})
	if err != nil {
		return err
	}

	srv := newServer(ln, id, secure.Profile{}, func(_ peer.Reach, m protocol.Message) {
		// 正文不进日志：加密只保护线路，日志里躺着明文等于白干。
		slog.Info("received message", "type", m.Type, "peer", m.From, "bytes", len(m.Body))
	})
	defer srv.shutdown()

	return srv.serve()
}

// Listen 在默认地址上监听 TCP，失败只记日志。
func Listen(id *identity.Identity) {
	if err := ListenOn(id, defaultAddr); err != nil {
		slog.Error("listen failed", "err", err)
	}
}

// Dial 连接默认地址，完成握手后发一条 greeting。
//
// 它是一条双向探针：既确认对端可达，也确认对方确实是它自称的那个身份——握手失败
// 会明确报出来，而不是像过去那样只要端口开着就算成功。
func Dial(id *identity.Identity) {
	conn, err := transport.Dial(transport.Endpoint{Network: transport.NetworkTCP, Addr: defaultAddr}, dialTimeout)
	if err != nil {
		slog.Error("dial failed", "addr", defaultAddr, "err", err)
		return
	}
	defer conn.Close()

	// 期望身份留空：这里只是探活，接受对端是谁并把它打印出来。
	sc, err := secure.Dial(conn, id, "", secure.Profile{})
	if err != nil {
		slog.Error("handshake failed", "addr", defaultAddr, "err", err)
		return
	}
	defer sc.Close()

	slog.Info("peer authenticated", "addr", defaultAddr, "peer", sc.PeerID())

	if err := sc.WriteMessage(uint8(protocol.TypeGreeting), []byte("Hello, server!")); err != nil {
		slog.Error("write failed", "addr", defaultAddr, "err", err)
	}
}

// daemonConfig 是 daemon 子命令解析出来的参数。
type daemonConfig struct {
	id   *identity.Identity
	name string
	port uint16

	// headless 强制使用行式 REPL。默认情况下，stdin 不是终端时也会自动降级，
	// 所以这个开关只在"终端里但想要行式交互"时才需要。
	headless bool

	// debug 把日志级别切到 Debug。
	debug bool

	// noHistory 关闭聊天记录与手动节点表的落盘。
	//
	// 默认开启：绝大多数人期望重启之后记录还在。关闭时连目录都不会被创建，
	// 因此不会留下任何痕迹。
	noHistory bool
}

// runDaemon 启动发现层、TCP 监听与命令行交互，阻塞直到 ctx 被取消或任一层出错。
//
// 收尾顺序：ctx 取消后先停监听（不再接新连接、关闭已建立的连接），再等发现层
// 把 socket 关干净，最后等全屏界面恢复完终端状态才返回。REPL 的 stdin 读无法
// 取消，是这里唯一不等待的 goroutine——它随进程结束一起消失。
func runDaemon(ctx context.Context, cfg daemonConfig) error {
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
	// 任何一步失败都只降级成"这次不记录"，不阻止 daemon 启动。
	hist := openHistory(cfg.noHistory, store)

	// 决定交互方式。stdin 不是终端时（管道喂命令、重定向输出、跑在服务里）
	// 全屏界面无法工作，必须降级到行式 REPL。
	headless := cfg.headless || !stdinIsTTY()
	slog.Info("ui ready", "headless", headless, "forced", cfg.headless)

	// 出站发送只有一份实现，两个前端共用同一个函数值。这里构造一次而不是各处
	// 现造：M2 的加密握手、手动连接都只改 sender 一处，而 sender 现在带上了每个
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

	// 出站消息在成功之后记一笔。包在 sender 外面而不是散在各前端，两个前端就都
	// 覆盖到了。
	baseSend := newSender(cfg.id, local).Send
	sendFn := baseSend
	if hist != nil {
		sendFn = func(to peer.Peer, body string) (peer.Reach, error) {
			reach, err := baseSend(to, body)
			if err == nil {
				hist.appendOutbound(to.ID, body)
			}
			return reach, err
		}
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

	var srv *server
	var uiDone <-chan struct{}
	if headless {
		srv = newServer(ln, cfg.id, local, nil)
		// 行式界面没有接管终端，也就没有需要收尾的终端状态，
		// uiDone 保持 nil，收尾时跳过等待。
	} else {
		srv = newServer(ln, cfg.id, local, nil)
		uiDone = startTUI(ctx, cancel, cfg, store, srv, inbox, uiDeps{
			send:    sendFn,
			connect: connectFn,
			history: historyLoader(hist),
		})
	}

	srv.onMsg = func(r peer.Reach, m protocol.Message) {
		if hist != nil {
			hist.appendInbound(m.From, m.Body)
		}
		deliver(r, m)
	}

	slog.Info("daemon starting",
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
	send    func(peer.Peer, string) (peer.Reach, error)
	connect func(string) (peer.Peer, error)
	history func(string) []tui.HistoryEntry // nil 表示不读历史
}

// startTUI 启动全屏界面。它在后台运行，界面退出即视为请求整体停止。
//
// inbox 由调用方建好并负责往里投递——入站消息的落盘与分发都在 runDaemon 一处完成，
// 界面只是消费者。ui 是网络层注入的依赖：界面因此既不拨号、也不握过手，更不需要
// 知道自己接的是不是 TCP。
//
// 返回的通道在界面完全退出、终端状态恢复之后关闭；调用方必须等到它关闭才能返回，
// 进程一旦结束，界面没做完的终端恢复就再也没有机会执行了。
func startTUI(ctx context.Context, cancel context.CancelFunc, cfg daemonConfig, store *peer.Store, srv *server, inbox <-chan tui.IncomingMsg, ui uiDeps) <-chan struct{} {
	// 全屏界面独占终端，日志必须先离开 stderr：一行日志就足以让输入行错位。
	restore := redirectLogsToConfigFile()

	model := tui.New(tui.Deps{
		SelfID:        cfg.id.ID(),
		SelfName:      cfg.name,
		Port:          cfg.port,
		Store:         store,
		Inbox:         inbox,
		Quit:          cancel,
		OnlineTimeout: beacon.DefaultTimeout,
		Send:          ui.send,
		Connect:       ui.connect,
		History:       ui.history,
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

// parseDaemon 解析 daemon 子命令的参数，并把参数收敛到 announce 能接受的范围内。
func parseDaemon(args []string, id *identity.Identity) (daemonConfig, error) {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	name := fs.String("name", defaultName(id), "本节点的展示名")
	port := fs.Int("port", defaultPort, "对端可访问的 TCP 端口，随 announce 一起广播")
	headless := fs.Bool("headless", false, "强制使用行式 REPL（stdin 非终端时会自动降级）")
	debug := fs.Bool("debug", false, "输出 Debug 级日志，包含每轮广播的噪音")
	noHistory := fs.Bool("no-history", false, "不把聊天记录与手动节点写入磁盘")

	if err := fs.Parse(args); err != nil {
		return daemonConfig{}, err
	}
	if *port < 1 || *port > 65535 {
		return daemonConfig{}, fmt.Errorf("port out of range: %d", *port)
	}
	if len(*name) > discovery.MaxNameLen {
		return daemonConfig{}, fmt.Errorf("name too long: %d bytes, max %d", len(*name), discovery.MaxNameLen)
	}

	return daemonConfig{
		id:        id,
		name:      *name,
		port:      uint16(*port),
		headless:  *headless,
		debug:     *debug,
		noHistory: *noHistory,
	}, nil
}

// defaultName 返回默认展示名：主机名，取不到时退回身份 ID 的短形式。
func defaultName(id *identity.Identity) string {
	if host, err := os.Hostname(); err == nil && host != "" {
		return host
	}
	return identity.ShortID(id.ID())
}

// usage 打印子命令列表。
func usage() {
	fmt.Println("usage: ghostnet <start|listen|dial|daemon>")
}

// main 程序入口：初始化日志，再按命令行参数分发到各子命令。
//
// start 是正常用法，它自己负责身份与配置的引导；其余子命令是低层入口，先加载身份
// 再按参数行事。
func main() {
	setupLogging()

	if len(os.Args) < 2 {
		usage()
		return
	}

	if os.Args[1] == "start" {
		err := runStart(os.Args[2:])
		if errors.Is(err, flag.ErrHelp) {
			// -h / --help 是用户的正常请求，flag 包用它来中断解析。
			return
		}
		if err != nil {
			slog.Error("start failed", "err", err)
			os.Exit(1)
		}
		slog.Info("stopped")
		return
	}

	id, err := identity.LoadOrCreate()
	if err != nil {
		slog.Error("load or create identity failed", "err", err)
		os.Exit(1)
	}
	slog.Info("identity loaded", "id", id.ID())

	switch os.Args[1] {
	case "listen":
		Listen(id)
	case "dial":
		Dial(id)
	case "daemon":
		cfg, err := parseDaemon(os.Args[2:], id)
		if err != nil {
			// -h / --help 是用户的正常请求，flag 包用它来中断解析。
			// 这不是错误，不该打 ERROR 日志、也不该用非零码退出。
			if errors.Is(err, flag.ErrHelp) {
				return
			}
			slog.Error("bad daemon arguments", "err", err)
			os.Exit(2)
		}
		setLogLevel(cfg.debug)

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()

		if err := runDaemon(ctx, cfg); err != nil {
			slog.Error("daemon stopped", "err", err)
			os.Exit(1)
		}
		slog.Info("daemon stopped")
	default:
		usage()
	}
}
