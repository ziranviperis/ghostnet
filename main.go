package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"

	"github.com/ziranviperis/ghostnet/internal/beacon"
	"github.com/ziranviperis/ghostnet/internal/discovery"
	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/protocol"
)

const defaultAddr = "127.0.0.1:9000"

// defaultPort 是 daemon 默认广播并监听的端口，必须与 defaultAddr 里的端口一致。
const defaultPort = 9000

// ListenOn 在 addr 上监听 TCP，并发处理每条连接，直到 listener 被关闭。
//
// 它是 listen 子命令的实现，也是"只用 TCP、不跑发现层"时的最小服务端。
func ListenOn(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	srv := newServer(ln, func(_ net.Addr, m protocol.Message) {
		slog.Info("received message", "type", m.Type, "peer", m.From, "body", m.Body)
	})
	defer srv.shutdown()

	return srv.serve()
}

// Listen 在默认地址上监听 TCP，失败只记日志。
func Listen() {
	if err := ListenOn(defaultAddr); err != nil {
		slog.Error("listen failed", "err", err)
	}
}

// Dial 连接默认地址，发送一条 greeting 消息后断开。用于手工敲一下对端是否可达。
func Dial() {
	addr := defaultAddr

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		slog.Error("dial failed", "addr", addr, "err", err)
		return
	}
	defer conn.Close()

	if err := protocol.WriteMessage(conn, protocol.Message{Type: "greeting", From: "client", Body: "Hello, server!"}); err != nil {
		slog.Error("write failed", "addr", addr, "err", err)
		return
	}
}

// daemonConfig 是 daemon 子命令解析出来的参数。
type daemonConfig struct {
	id   *identity.Identity
	name string
	port uint16
}

// runDaemon 启动发现层、TCP 监听与命令行交互，阻塞直到 ctx 被取消或任一层出错。
//
// 收尾顺序：ctx 取消后先停监听（不再接新连接、关闭已建立的连接），再等发现层
// 把 socket 关干净，最后返回。REPL 的 stdin 读无法取消，是这里唯一不等待的
// goroutine——它随进程结束一起消失。
func runDaemon(ctx context.Context, cfg daemonConfig) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	listenAddr := net.JoinHostPort("0.0.0.0", strconv.Itoa(int(cfg.port)))
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", listenAddr, err)
	}

	store := peer.NewStore()
	ann := discovery.NewAnnounce(cfg.id, cfg.name, cfg.port)

	r := &repl{store: store, me: cfg.id, quit: cancel}
	srv := newServer(ln, r.onMessage)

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

	go r.watchPeers(ctx)
	go r.run()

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

	return runErr
}

// parseDaemon 解析 daemon 子命令的参数，并把参数收敛到 announce 能接受的范围内。
func parseDaemon(args []string, id *identity.Identity) (daemonConfig, error) {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	name := fs.String("name", defaultName(id), "本节点的展示名")
	port := fs.Int("port", defaultPort, "对端可访问的 TCP 端口，随 announce 一起广播")

	if err := fs.Parse(args); err != nil {
		return daemonConfig{}, err
	}
	if *port < 1 || *port > 65535 {
		return daemonConfig{}, fmt.Errorf("port out of range: %d", *port)
	}
	if len(*name) > discovery.MaxNameLen {
		return daemonConfig{}, fmt.Errorf("name too long: %d bytes, max %d", len(*name), discovery.MaxNameLen)
	}

	return daemonConfig{id: id, name: *name, port: uint16(*port)}, nil
}

// defaultName 返回默认展示名：主机名，取不到时退回身份 ID 的短形式。
func defaultName(id *identity.Identity) string {
	if host, err := os.Hostname(); err == nil && host != "" {
		return host
	}
	return identity.ShortID(id.ID())
}

// main 程序入口：初始化日志与身份，再按命令行参数分发到各子命令。
func main() {
	setupLogging()

	id, err := identity.LoadOrCreate()
	if err != nil {
		slog.Error("load or create identity failed", "err", err)
		os.Exit(1)
	}
	slog.Info("identity loaded", "id", id.ID())

	if len(os.Args) < 2 {
		fmt.Println("usage: ghostnet <listen|dial|daemon>")
		return
	}

	switch os.Args[1] {
	case "listen":
		Listen()
	case "dial":
		Dial()
	case "daemon":
		cfg, err := parseDaemon(os.Args[2:], id)
		if err != nil {
			slog.Error("bad daemon arguments", "err", err)
			os.Exit(2)
		}

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()

		if err := runDaemon(ctx, cfg); err != nil {
			slog.Error("daemon stopped", "err", err)
			os.Exit(1)
		}
		slog.Info("daemon stopped")
	default:
		fmt.Println("usage: ghostnet <listen|dial|daemon>")
	}
}
