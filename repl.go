package main

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/protocol"
)

// 出站连接的超时：局域网里对端应该秒回，3 秒不通就是真不通。
const (
	dialTimeout  = 3 * time.Second
	writeTimeout = 3 * time.Second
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

// repl 是 daemon 的命令行交互层：读 stdin 上的命令、打印入站消息、显示节点变化。
//
// 它同时被多个 goroutine 调用（每个入站连接一个、节点监看一个、用户输入一个），
// 因此所有对 stdout 的写入都必须经过 printLine 加锁，否则多行输出会交织在一起。
type repl struct {
	store *peer.Store
	me    *identity.Identity
	quit  func() // 请求整体停止（/quit 用它取消 ctx）

	mu sync.Mutex
}

// printLine 是唯一的 stdout 写入口，加锁保证整行原子。
func (r *repl) printLine(a ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Println(a...)
}

// onMessage 打印一条入站消息。作为 server 的回调，在连接 goroutine 里被调用。
func (r *repl) onMessage(from net.Addr, m protocol.Message) {
	name := r.displayName(m.From)
	if m.Type == "chat" {
		r.printLine(fmt.Sprintf("%s: %s", name, m.Body))
		return
	}
	// 非 chat 类型（比如早期的 greeting 演示）也照常显示，但标出类型便于区分。
	r.printLine(fmt.Sprintf("%s [%s] %s", name, m.Type, m.Body))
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
		r.printLine(fmt.Sprintf("+ %s  %s  %s", identity.ShortID(p.ID), name, p.Addr))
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
	r.printLine("ghostnet daemon started")
	r.printLine("  /peers              列出当前发现的节点")
	r.printLine("  /msg <id|name> <文本>  给某个节点发一条消息")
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
		case "/msg":
			r.handleMsg(rest)
		case "/quit", "/exit":
			r.quit()
			return
		case "/help":
			r.printLine("/peers  /msg <id|name> <文本>  /quit")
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
			identity.ShortID(p.ID), name, p.Addr, time.Since(p.LastSeen).Truncate(time.Second)))
	}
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
	r.send(target, strings.TrimSpace(text))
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

// send 向一个节点投递一条消息。
//
// 每条消息单独建连、发完即关：MVP 阶段不维护连接池，也就不需要处理重连、
// 心跳、对端掉线这些事情。局域网里多一次握手的开销可以忽略。
func (r *repl) send(target peer.Peer, text string) {
	conn, err := net.DialTimeout("tcp", target.Addr, dialTimeout)
	if err != nil {
		r.printLine(fmt.Sprintf("发送失败：连不上 %s（%v）", target.Addr, err))
		return
	}
	defer conn.Close()

	if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		r.printLine(fmt.Sprintf("发送失败：%v", err))
		return
	}

	msg := protocol.Message{Type: "chat", From: r.me.ID(), Body: text}
	if err := protocol.WriteMessage(conn, msg); err != nil {
		r.printLine(fmt.Sprintf("发送失败：%v", err))
		return
	}

	name := target.Name
	if name == "" {
		name = identity.ShortID(target.ID)
	}
	r.printLine(fmt.Sprintf("-> %s: %s", name, text))
}
