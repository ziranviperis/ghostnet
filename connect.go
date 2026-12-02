package main

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/ziranviperis/ghostnet/internal/discovery"
	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/secure"
	"github.com/ziranviperis/ghostnet/internal/transport"
)

// connector 实现手动连接：拨一个地址、完成握手、把对端登记进节点表。
//
// 它与 sender 是两条相反的路径：sender 发消息给一个**已知身份**的节点；手动连接
// 手里只有地址、没有身份，握手的产出恰恰就是身份。所以这里的 expectID 是空的。
type connector struct {
	me    *identity.Identity
	store *peer.Store

	// local 是本端随档案一起发出的名字与监听地址。
	local secure.Profile
}

// Connect 连接 addr 并把对端登记为手动来源，返回登记之后的节点。
//
// 失败时不会往节点表里写任何东西：连不上或认证失败都不该留下一个半成品记录。
func (c connector) Connect(addr string) (peer.Peer, error) {
	ep, err := parseConnectAddr(addr)
	if err != nil {
		return peer.Peer{}, err
	}

	conn, err := transport.Dial(ep, dialTimeout)
	if err != nil {
		return peer.Peer{}, fmt.Errorf("连不上 %s（%v）", ep, err)
	}
	defer conn.Close()

	// expectID 留空：手动连接不知道对面是谁，这正是握手要告诉我们的事情。
	sc, err := secure.Dial(conn, c.me, "", c.local)
	if err != nil {
		return peer.Peer{}, fmt.Errorf("与 %s 认证失败（%v）", ep, err)
	}
	defer sc.Close()

	// 名字来自对方在加密通道里自报的档案——手动连接没有广播可查，这是唯一的来源。
	c.store.AddManual(sc.PeerID(), sc.PeerProfile().Name, ep)

	p, ok := c.lookup(sc.PeerID())
	if !ok {
		return peer.Peer{}, errors.New("登记之后在节点表里找不到该节点")
	}
	return p, nil
}

// lookup 从节点表里取出一个节点。
func (c connector) lookup(id string) (peer.Peer, bool) {
	for _, p := range c.store.Snapshot() {
		if p.ID == id {
			return p, true
		}
	}
	return peer.Peer{}, false
}

// parseConnectAddr 把用户输入的地址解析成 Endpoint。
//
// 要求写明端口：省掉端口就得猜一个默认值，而猜错的表现是"连上了但对面不是我要的
// 那个服务"，比直接报错难排查得多。
func parseConnectAddr(s string) (transport.Endpoint, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return transport.Endpoint{}, errors.New("要给出地址，例如 /connect 172.16.181.165:9201")
	}

	host, _, err := net.SplitHostPort(s)
	if err != nil {
		return transport.Endpoint{}, fmt.Errorf("地址要写成 ip:port（IPv6 写成 [addr]:port）：%v", err)
	}
	if strings.TrimSpace(host) == "" {
		return transport.Endpoint{}, errors.New("地址里缺少主机部分")
	}

	// 判 IPv6 时先剥掉 zone：链路本地地址写成 [fe80::1%ens33]:9201 时，
	// net.ParseIP 会因为那个 %ens33 返回 nil，直接判成 IPv4 就错了。
	// zone 本身要留在 Addr 里，拨号时它是必需的。
	hostNoZone := host
	if i := strings.LastIndex(host, "%"); i >= 0 {
		hostNoZone = host[:i]
	}
	network := transport.NetworkTCP
	if ip := net.ParseIP(hostNoZone); ip != nil && ip.To4() == nil {
		network = transport.NetworkTCP6
	}

	ep := transport.Endpoint{Network: network, Addr: s}
	if err := ep.Validate(); err != nil {
		return transport.Endpoint{}, err
	}
	return ep, nil
}

// endpointFromAddr 把 socket 地址转成 Endpoint。
//
// socket 地址本身可能已经是 IPv6（形如 [fd00::165]:60218），按冒号数量粗判网络类型，
// 只用于展示，不影响拨号。
func endpointFromAddr(a net.Addr) transport.Endpoint {
	if a == nil {
		return transport.Endpoint{}
	}
	host, _, err := net.SplitHostPort(a.String())
	network := transport.NetworkTCP
	if err == nil && strings.Contains(host, ":") {
		network = transport.NetworkTCP6
	}
	return transport.Endpoint{Network: network, Addr: a.String()}
}

// endpointsFromProfile 把对端自报的档案地址转成 Endpoint 列表。
//
// 这些地址只是对端的声明，不代表它此刻真的在听——单独存放、单独展示，不和实际连上
// 的地址混在一起。
func endpointsFromProfile(p secure.Profile) []transport.Endpoint {
	out := make([]transport.Endpoint, 0, len(p.Endpoints))
	for _, ep := range p.Endpoints {
		out = append(out, transport.Endpoint{Network: ep.Network, Addr: ep.Addr})
	}
	return out
}

// localProfile 构造本端随握手发出的档案。
//
// 地址取自本机可用的组播网卡：对手动连接来说，这是对端唯一能拿到的"我该往哪儿连
// 回来"的信息——它自己的 socket 层只看得到我们的临时源端口。
func localProfile(name string, port uint16, ifaces []discovery.Candidate, v6 []net.IP) secure.Profile {
	portText := strconv.Itoa(int(port))
	p := secure.Profile{Name: name}
	for _, c := range ifaces {
		p.Endpoints = append(p.Endpoints, secure.ProfileEndpoint{
			Network: transport.NetworkTCP,
			Addr:    net.JoinHostPort(c.IP.String(), portText),
		})
	}
	for _, ip := range v6 {
		p.Endpoints = append(p.Endpoints, secure.ProfileEndpoint{
			Network: transport.NetworkTCP6,
			Addr:    net.JoinHostPort(ip.String(), portText),
		})
	}
	return p
}
