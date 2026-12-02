// Package beacon 负责把 discovery 的能力接到网络上：加入组播组、按间隔广播本机
// announce、接收并校验对端 announce、把线索写进 peer.Store，以及清理过期节点。
//
// 本包是 discovery 的运行时层。discovery 只做纯逻辑（编解码、网卡筛选），不持有
// socket、不起 goroutine；socket、goroutine、定时器都集中在这里。
package beacon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/ziranviperis/ghostnet/internal/discovery"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/transport"
)

// 默认的广播间隔与节点超时。
//
// 超时取广播间隔的三倍，允许连续丢两个包仍判定在线；清理与广播同频，
// 因此节点从最后一次 announce 到被移除，间隔落在 [Timeout, Timeout+Interval)。
const (
	DefaultInterval = 3 * time.Second
	DefaultTimeout  = 10 * time.Second
)

// Config 是 Run 的启动参数。
type Config struct {
	Announce discovery.Announce // 本机要广播的内容
	Store    *peer.Store        // 收到的线索写到这里

	Interval time.Duration // 广播间隔，0 表示用 DefaultInterval
	Timeout  time.Duration // 节点超时，0 表示用 DefaultTimeout
}

// withDefaults 把零值字段填成默认值。
//
// 非正值（负数）也当作零值处理：一个负的间隔没有意义，静默回落到默认值比让
// time.NewTicker 直接 panic 更好。
func (c Config) withDefaults() Config {
	if c.Interval <= 0 {
		c.Interval = DefaultInterval
	}
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}
	return c
}

// groupAddr 返回 discovery 组播组对应的 UDP 地址。
func groupAddr() *net.UDPAddr {
	ip := net.ParseIP(discovery.Group)
	if ip == nil {
		// discovery.Group 是编译期常量，解析失败意味着它被改坏了，属于程序错误。
		panic("beacon: discovery.Group is not a valid IP address: " + discovery.Group)
	}
	return &net.UDPAddr{IP: ip, Port: discovery.Port}
}

// Run 启动局域网发现，阻塞直到 ctx 被取消。
//
// 行为约定：
//   - 用 discovery.LocalInterfaces 枚举网卡，为每张网卡开一对 socket；单张网卡
//     开失败只跳过它并记警告，一张都开不出来才返回错误；
//   - announce 只编码一次，所有网卡、所有轮次复用同一份字节；
//   - 返回时所有 goroutine 已退出、所有 socket 已关闭。
//
// 关闭的坑：recvLoop 阻塞在 ReadFromUDP 上，ctx 取消不会让它返回，所以单靠
// ctx.Done 加 WaitGroup 会永久挂住。必须有东西在 ctx 取消时关闭 socket，让读
// 操作以错误返回，循环再把"ctx 已取消时的读错误"当作正常收尾而非故障。
func Run(ctx context.Context, cfg Config) error {
	cfg = cfg.withDefaults()
	if cfg.Store == nil {
		return errors.New("beacon: Config.Store must not be nil")
	}

	// 先编码：非法 announce 应当在任何 socket 打开之前就失败。
	payload, err := discovery.Marshal(cfg.Announce)
	if err != nil {
		return fmt.Errorf("beacon: marshal announce: %w", err)
	}

	cands, err := discovery.LocalInterfaces()
	if err != nil {
		return fmt.Errorf("beacon: enumerate interfaces: %w", err)
	}

	group := groupAddr()
	links := make([]*link, 0, len(cands))
	for _, c := range cands {
		l, err := openLink(c, group)
		if err != nil {
			slog.Warn("beacon: skip interface", "iface", c.Name, "err", err)
			continue
		}
		links = append(links, l)
	}
	if len(links) == 0 {
		return errors.New("beacon: no usable multicast interface")
	}

	// 兜底：任何提前返回的路径都不能漏掉 socket。
	// 正常路径下 startShutdown 已经关过一次，close 是幂等的，这里不会有害。
	defer func() {
		for _, l := range links {
			l.close()
		}
	}()

	slog.Info("beacon: discovery started",
		"id", cfg.Announce.ID,
		"name", cfg.Announce.Name,
		"interfaces", len(links),
		"interval", cfg.Interval,
		"timeout", cfg.Timeout,
	)

	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		sendLoop(ctx, links, payload, cfg.Interval)
	}()

	for _, l := range links {
		wg.Add(1)
		// 显式把 l 传进去，避免依赖闭包捕获循环变量的语义。
		go func(l *link) {
			defer wg.Done()
			recvLoop(ctx, l, cfg)
		}(l)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		expireLoop(ctx, cfg)
	}()

	<-ctx.Done()

	// 顺序关键：先关 socket 把阻塞在 ReadFromUDP 上的 recvLoop 踢醒，
	// 再等它们退出。反过来会永久死锁。
	for _, l := range links {
		l.close()
	}
	wg.Wait()

	slog.Info("beacon: discovery stopped", "interfaces", len(links))
	return nil
}

// sendLoop 按 interval 向每张网卡各发一份 payload，直到 ctx 取消。
//
// 每张网卡必须独立发送：组播的出口网卡由 socket 决定，一次 WriteTo 只能覆盖
// 一张网卡。
func sendLoop(ctx context.Context, links []*link, payload []byte, interval time.Duration) {
	sendAll := func() {
		for _, l := range links {
			if _, err := l.send.WriteToUDP(payload, l.group); err != nil {
				slog.Warn("beacon: send failed", "iface", l.ifi.Name, "err", err)
			}
		}
	}

	// 启动时立刻发一次，不等第一个 tick：否则两台同时启动的机器最坏要等
	// 两个间隔才能互相看见。
	sendAll()

	t := time.NewTicker(interval)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sendAll()
		}
	}
}

// recvLoop 从单张网卡收包，解码校验后写入 Store，直到 ctx 取消。
//
// 规则：
//   - 本机会收到自己发出的 announce——组播自环是刻意打开的，否则同机两个实例
//     互相看不见。必须按 Announce.ID 与本机 ID 比对后丢弃，不能靠来源地址判断，
//     因为多网卡下本机的来源地址不止一个；
//   - 对端地址由"收包得到的源 IP + announce 里的 Port"拼出来，announce 自身不带
//     地址字段；
//   - LastSeen 用接收时刻的本地时钟盖章，不采信对端时钟；
//   - peer.Store 每个 ID 只存一个地址，多网卡下同一个节点会来回覆盖。这一轮先
//     接受这个行为，合并策略等接线跑通后再定。
func recvLoop(ctx context.Context, l *link, cfg Config) {
	buf := make([]byte, discovery.MaxAnnounceSize)

	for {
		n, src, err := l.recv.ReadFromUDP(buf)
		if err != nil {
			// 关闭 socket 踢醒读操作时也会走这里；ctx 已取消就是正常收尾。
			select {
			case <-ctx.Done():
				return
			default:
			}
			// 真错误：这张网卡出问题了，但不该拖垮整体，也不该永久失聪。
			// 暂停一下再继续，避免在持续出错时变成忙等。
			slog.Warn("beacon: recv failed", "iface", l.ifi.Name, "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}

		ann, err := discovery.Unmarshal(buf[:n])
		if err != nil {
			// 组播组里什么人都能发东西，坏报文只调试时可见，不该刷屏。
			slog.Debug("beacon: drop malformed announce", "iface", l.ifi.Name, "from", src, "err", err)
			continue
		}

		if ann.ID == cfg.Announce.ID {
			continue // 自己发的，环回送回来的一份
		}

		addr := net.JoinHostPort(src.IP.String(), strconv.Itoa(int(ann.Port)))
		cfg.Store.Observe(peer.Observation{
			ID:   ann.ID,
			Name: ann.Name,
			// 地址是从组播源 IP 推断出来的：IPv4 局域网里成立，跨网段和公网就不成立
			// 了，那时必须靠 announce 显式携带地址（M3）。
			Addr: transport.Endpoint{Network: transport.NetworkTCP, Addr: addr},
			At:   time.Now(),
		})
		slog.Debug("beacon: peer seen",
			"id", ann.ID,
			"name", ann.Name,
			"addr", addr,
			"iface", l.ifi.Name,
		)
	}
}

// expireLoop 定期清理超时节点，直到 ctx 取消。
//
// 清理周期取 Interval：既保证节点在 Timeout+Interval 之内消失，又不至于让
// 空表也高频空转。
func expireLoop(ctx context.Context, cfg Config) {
	t := time.NewTicker(cfg.Interval)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n := cfg.Store.Expire(cfg.Timeout); n > 0 {
				slog.Info("beacon: peers expired", "count", n)
			}
		}
	}
}
