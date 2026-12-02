// Package transport 把「连上某个对端」和「在某个地址上等着被连」收敛成按
// Endpoint 工作的一对函数。
//
// 它存在的理由不是抽象连接——`secure` 只认 `net.Conn`，本来就不关心底下是什么。
// 真正需要收敛的是**地址的来源**：M2 之后一个节点会同时挂着来自发现层的、手动
// 添加的、持久化恢复的多个地址，而它们各自带着不同的过期策略。把这些地址统一
// 表达成 Endpoint，拨号与监听的调用点就只剩这一处。
//
// # deadline 契约
//
// 返回的连接必须支持 SetDeadline。会话层靠它实现握手时限与空闲超时，一个不支持
// deadline 的连接会让不说话的対端永久占住 goroutine。将来要接入不满足这个契约
// 的链路（半双工无线电之类），必须先改会话层的超时机制，而不是在这里放宽接口。
package transport

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// 已实现的网络类型。取值直接作为 net.Dial / net.Listen 的 network 参数。
//
// 这里刻意只有 tcp 与 tcp6：有线与无线在操作系统层面根本无法区分，IPv4 与 IPv6
// 的区别也只是 network 参数。真正需要新实现的只有非 IP 链路，那是 M3 的事。
const (
	NetworkTCP  = "tcp"
	NetworkTCP6 = "tcp6"
)

var (
	// ErrUnknownNetwork 表示 Network 不是本实现支持的取值。
	ErrUnknownNetwork = errors.New("transport: 不支持的网络类型")
	// ErrInvalidEndpoint 表示 Addr 无法解析成 host:port。
	ErrInvalidEndpoint = errors.New("transport: 地址无效")
)

// Endpoint 是一个可达地址。
//
// Network 大小写不敏感，实际使用时一律按小写处理。
type Endpoint struct {
	Network string
	Addr    string
}

// String 返回可读形式，用于日志与界面，例如 tcp://172.16.181.165:9202。
func (e Endpoint) String() string {
	return e.Network + "://" + e.Addr
}

// Key 返回用于去重的归一化键。
//
// 归一化只做大小写折叠与首尾空白裁剪：IPv6 的十六进制和主机名都不区分大小写，
// 所以折叠是安全的。**不做**更多改写（比如把域名解析成 IP），那会把两个本来
// 不同的地址合并成一个，而这些地址将来可能分别属于不同的可达路径。
func (e Endpoint) Key() string {
	n := e.normalized()
	return n.Network + "|" + strings.ToLower(n.Addr)
}

// Validate 检查 Network 受支持、Addr 能解析成 host:port。
//
// 监听场景允许空主机（`:9202` 表示所有网卡），所以这里不强制主机非空——空主机在
// 拨号时会被 net.Dial 自己拒绝。
func (e Endpoint) Validate() error {
	n := e.normalized()
	switch n.Network {
	case NetworkTCP, NetworkTCP6:
	default:
		return fmt.Errorf("%w: %q", ErrUnknownNetwork, e.Network)
	}
	if n.Addr == "" {
		return fmt.Errorf("%w: 地址为空", ErrInvalidEndpoint)
	}
	if _, _, err := net.SplitHostPort(n.Addr); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidEndpoint, err)
	}
	return nil
}

// normalized 返回折叠过大小写、裁掉首尾空白的形式。
func (e Endpoint) normalized() Endpoint {
	return Endpoint{
		Network: strings.ToLower(strings.TrimSpace(e.Network)),
		Addr:    strings.TrimSpace(e.Addr),
	}
}

// Dial 连接到 ep，超时为 timeout。
//
// 底层错误原样返回，不在这里包装上下文：调用方知道它想连的是谁，比这里更合适
// 补上一句"连不上 X"。
func Dial(ep Endpoint, timeout time.Duration) (net.Conn, error) {
	if err := ep.Validate(); err != nil {
		return nil, err
	}
	n := ep.normalized()
	return net.DialTimeout(n.Network, n.Addr, timeout)
}

// Listener 是一个已建立的监听器。
//
// 只保留 server 用到的两个方法，外加一个能报告实际绑定地址的 Endpoint：监听
// `:0` 时请求的地址和实际端口不是一回事，后续广播必须用后者。
type Listener interface {
	Accept() (net.Conn, error)
	Close() error
	Endpoint() Endpoint
}

// netListener 用 net.Listener 实现 Listener。
type netListener struct {
	ln net.Listener
	ep Endpoint
}

// Accept 等待并返回一条新连接。
func (l *netListener) Accept() (net.Conn, error) { return l.ln.Accept() }

// Close 关闭监听器。对已经关闭的监听器重复调用只会得到错误，不会 panic。
func (l *netListener) Close() error { return l.ln.Close() }

// Endpoint 返回实际绑定的地址，而不是 Listen 时请求的那个。
func (l *netListener) Endpoint() Endpoint { return l.ep }

// Listen 在 ep 上开始监听。
//
// 返回的 Listener 的 Endpoint() 是**实际绑定**的地址：请求 `127.0.0.1:0` 时它会
// 带上内核分配的真实端口。
func Listen(ep Endpoint) (Listener, error) {
	if err := ep.Validate(); err != nil {
		return nil, err
	}
	n := ep.normalized()
	ln, err := net.Listen(n.Network, n.Addr)
	if err != nil {
		return nil, fmt.Errorf("监听 %s: %w", n, err)
	}
	return &netListener{
		ln: ln,
		ep: Endpoint{Network: n.Network, Addr: ln.Addr().String()},
	}, nil
}
