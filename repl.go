package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/protocol"
)

// minPeerKeyLen 是通过 ID 前缀选中节点时要求的最短长度，避免一个字符匹配到一堆人。
const minPeerKeyLen = 4

// stdinIsTTY 判断标准输入是否连着一个终端。
//
// 管道喂命令、重定向输出、以及跑在服务管理器下时，stdin 都不是字符设备。这类
// 场景下全屏界面无法工作，必须降级到行式 REPL。用字符设备位判断即可，不需要
// 引入额外依赖。
func stdinIsTTY() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// repl 是行式交互层：读 stdin 上的命令、打印入站消息、显示节点变化。
//
// 它同时被多个 goroutine 调用（每个入站连接一个、节点监看一个、用户输入一个），
// 因此所有对 stdout 的写入都必须经过 printLine 加锁，否则多行输出会交织在一起。
type repl struct {
	store   *peer.Store
	me      *identity.Identity
	quit    func()                                                            // 请求整体停止（/quit 用它取消 ctx）
	sendFn  func(to peer.Peer, body string) (peer.Reach, peer.Failure, error) // 拨号并投递，REPL 不碰 net.Dial
	connect func(addr string) (peer.Peer, error)                              // 手动连接，同样不碰 net.Dial

	// out 是唯一的输出目标，nil 表示 os.Stdout。只有测试会设置它，
	// 用来把输出接走做断言；生产路径保持 nil。
	out io.Writer

	mu sync.Mutex
}

// printLine 是唯一的输出写入口，加锁保证整行原子。
func (r *repl) printLine(a ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := r.out
	if out == nil {
		out = os.Stdout
	}
	fmt.Fprintln(out, a...)
}

// onMessage 打印一条入站消息。作为 server 的回调，在连接 goroutine 里被调用。
//
// 行尾带上这次会话的地址：入站方向能看到的是 socket 层的临时源端口，以及对端自报的
// 监听地址——两者分开展示，因为后者只是声明，不是证明。
func (r *repl) onMessage(reach peer.Reach, m protocol.Message) {
	name := r.displayName(m.From)
	line := fmt.Sprintf("%s: %s", name, m.Body)
	if m.Type != protocol.TypeChat {
		// 非 chat 类型（比如早期的 greeting 演示）也照常显示，但标出类型便于区分。
		line = fmt.Sprintf("%s [%s] %s", name, m.Type, m.Body)
	}
	if label := reach.Label(false); label != "" {
		line += "    " + label
	}
	r.printLine(line)
}

// displayName 把 PeerID 映射成可读名字。查不到时退回 ID 短形式。
func (r *repl) displayName(id string) string {
	if id == r.me.ID() {
		return "me"
	}
	for _, p := range r.store.Snapshot() {
		if p.ID != id {
			continue
		}
		if p.Name != "" {
			return p.Name
		}
		break
	}
	return identity.ShortID(id)
}

// watchPeers 定期对比节点表，把"新出现"和"已消失"的节点打印出来。
//
// 没有它，daemon 跑起来是没有任何可见输出的——用户只能靠 /peers 手动查，
// 也就拿不到"刚发现了一个节点"这种即时反馈。
func (r *repl) watchPeers(ctx context.Context) {
	seen := map[string]peer.Peer{}

	print := func(p peer.Peer) {
		name := p.Name
		if name == "" {
			name = identity.ShortID(p.ID)
		}
		r.printLine(fmt.Sprintf("+ %s  %s  %s", identity.ShortID(p.ID), name, primaryAddr(p)))
	}

	t := time.NewTicker(time.Second)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cur := make(map[string]peer.Peer, len(seen))
			for _, p := range r.store.Snapshot() {
				cur[p.ID] = p
			}
			for id, p := range cur {
				if _, ok := seen[id]; !ok {
					print(p)
				}
			}
			for id := range seen {
				if _, ok := cur[id]; !ok {
					r.printLine(fmt.Sprintf("- %s", identity.ShortID(id)))
				}
			}
			seen = cur
		}
	}
}

// run 读取 stdin 上的命令直到输入结束或 /quit。
//
// stdin 上的阻塞读无法被 ctx 取消，所以这个函数不保证在 ctx 取消时返回；
// 进程退出时它随进程一起结束，调用方不应等待它。
func (r *repl) run() {
	r.printLine("ghostnet started")
	r.printLine("  /peers              列出当前发现的节点")
	r.printLine("  /msg <id|name> <文本>  给某个节点发一条消息")
	r.printLine("  /connect <ip:port>  手动连接一个节点（组播失效时用）")
	r.printLine("  /quit               退出")

	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "/") {
			r.printLine("命令要以 / 开头，输入 /help 看用法")
			continue
		}

		cmd, rest, _ := strings.Cut(line, " ")
		switch cmd {
		case "/peers":
			r.printPeers()
		case "/connect":
			r.handleConnect(rest)
		case "/msg":
			r.handleMsg(rest)
		case "/quit", "/exit":
			r.quit()
			return
		case "/help":
			r.printLine("/peers  /msg <id|name> <文本>  /connect <ip:port>  /quit")
		default:
			r.printLine("未知命令 " + cmd + "，输入 /help 看用法")
		}
	}
}

// printPeers 打印当前节点表的快照。
func (r *repl) printPeers() {
	peers := r.store.Snapshot()
	if len(peers) == 0 {
		r.printLine("(还没有发现任何节点)")
		return
	}
	r.printLine(fmt.Sprintf("%d 个节点：", len(peers)))
	for _, p := range peers {
		name := p.Name
		if name == "" {
			name = "-"
		}
		r.printLine(fmt.Sprintf("  %s  %-20s  %-22s  %s",
			identity.ShortID(p.ID), name, primaryAddr(p), time.Since(p.LastSeen()).Truncate(time.Second)))
	}
}

// primaryAddr 返回一个节点当前的首选地址，没有地址时给一个占位符。
func primaryAddr(p peer.Peer) string {
	if ep, ok := p.Primary(); ok {
		return ep.Addr
	}
	return "-"
}

// handleConnect 处理 "/connect <ip:port>"。
//
// 这是组播坏掉时的唯一通路：VPN 劫持组播、Wi-Fi 接入点丢组播、VMware 不转发组播
// 时，发现层什么都收不到，只能手输地址。
func (r *repl) handleConnect(rest string) {
	addr := strings.TrimSpace(rest)
	if addr == "" {
		r.printLine("用法：/connect <ip:port>")
		return
	}
	if r.connect == nil {
		r.printLine("连接失败：手动连接未初始化")
		return
	}

	r.printLine("连接 " + addr + " …")
	p, err := r.connect(addr)
	if err != nil {
		r.printLine("连接失败：" + err.Error())
		return
	}

	name := p.Name
	if name == "" {
		name = identity.ShortID(p.ID)
	}
	r.printLine(fmt.Sprintf("已连接 %s（%s）", name, identity.ShortID(p.ID)))
}

// handleMsg 处理 "/msg <id|name> <文本>"。
func (r *repl) handleMsg(rest string) {
	key, text, ok := strings.Cut(rest, " ")
	if !ok || strings.TrimSpace(text) == "" {
		r.printLine("用法：/msg <id 前缀|名字> <文本>")
		return
	}

	target, err := r.findPeer(key)
	if err != nil {
		r.printLine(err.Error())
		return
	}
	r.deliver(target, strings.TrimSpace(text))
}

// findPeer 按 ID 前缀或名字查找唯一节点。
func (r *repl) findPeer(key string) (peer.Peer, error) {
	if len(key) < minPeerKeyLen {
		return peer.Peer{}, fmt.Errorf("节点标识至少 %d 个字符，避免匹配到多个", minPeerKeyLen)
	}

	var matches []peer.Peer
	for _, p := range r.store.Snapshot() {
		switch {
		case strings.HasPrefix(p.ID, key):
			matches = append(matches, p)
		case p.Name != "" && strings.EqualFold(p.Name, key):
			matches = append(matches, p)
		}
	}

	switch len(matches) {
	case 0:
		return peer.Peer{}, fmt.Errorf("找不到节点 %q", key)
	case 1:
		return matches[0], nil
	default:
		var b strings.Builder
		fmt.Fprintf(&b, "节点 %q 匹配到 %d 个：", key, len(matches))
		for _, p := range matches {
			fmt.Fprintf(&b, " %s", identity.ShortID(p.ID))
		}
		return peer.Peer{}, fmt.Errorf("%s（请用更长的 ID 前缀）", b.String())
	}
}

// deliver 通过注入的发送函数投递一条消息，并把结果打印出来。
//
// 拨号与写帧都在注入的函数里完成：REPL 与全屏界面共用同一份实现，将来的加密
// 握手也只需要改那一处。
func (r *repl) deliver(target peer.Peer, text string) {
	// 生产路径一定注入了 sendFn（见 main.go 的 runDaemon）。这里是防将来新增的
	// 调用方或测试漏配：裸 nil 调用会 panic，而它常常发生在连接 goroutine 里，
	// 一次漏配就是整个进程消失在一个和发送毫无关系的堆栈上。
	if r.sendFn == nil {
		r.printLine("发送失败：发送功能未初始化")
		return
	}

	reach, kind, err := r.sendFn(target, text)
	if err != nil {
		msg := "发送失败"
		if kind != peer.FailureNone {
			msg += "（" + kind.String() + "）"
		}
		r.printLine(fmt.Sprintf("%s：%v", msg, err))
		return
	}

	name := target.Name
	if name == "" {
		name = identity.ShortID(target.ID)
	}
	line := fmt.Sprintf("-> %s: %s", name, text)
	if label := reach.Label(true); label != "" {
		line += "    " + label
	}
	r.printLine(line)
}
