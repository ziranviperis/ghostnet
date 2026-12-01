package beacon

import (
	"fmt"
	"log/slog"
	"net"

	"golang.org/x/net/ipv4"

	"github.com/ziranviperis/ghostnet/internal/discovery"
)

// link 是一张网卡上的一对 socket：recv 已加入组播组，send 用于向该网卡广播。
//
// group 存在这里是为了让 sendLoop 不必再解析一次组播地址，也让"这条 link 属于
// 哪个组"成为 link 自身的属性，而不是散在外面的隐式约定。
//
// 两个 socket 的关闭权归 Run 独占：各 loop 只读不关，避免关闭权分散后出现
// "谁先关"的竞态。
type link struct {
	ifi   *net.Interface
	group *net.UDPAddr
	recv  *net.UDPConn
	send  *net.UDPConn
}

// openLink 为一张网卡打开接收与发送两个 socket。
//
// 实现要点（已在真机上验证过，改动前先读）：
//   - 网卡必须用 net.InterfaceByIndex 取，不要用 net.InterfaceByName：中文网卡名
//     在按名字查找时有编码风险；
//   - 接收端用 net.ListenMulticastUDP 加入组播组；
//   - 必须打开组播自环（IP_MULTICAST_LOOP），否则同机两个实例互相看不见；
//   - 发送端必须是未连接的 socket，绑到本网卡地址后再设置 TTL=1 与出口网卡，
//     才能保证报文从指定网卡出去、且不越过本地网段；
//   - 设置出口网卡在 Windows 上可能返回 nil 而实际无效，因此失败只记警告，不致命。
//
// 上面几项设置（TTL、出口网卡、组播自环）标准库做不到，需要 golang.org/x/net/ipv4
// 的 PacketConn，或者用 syscall.RawConn 自己设套接字选项。引入前者会成为本项目的
// 第一个外部依赖，留到实现时决定。
func openLink(c discovery.Candidate, group *net.UDPAddr) (*link, error) {
	ifi, err := net.InterfaceByIndex(c.Index)
	if err != nil {
		return nil, fmt.Errorf("interface %d: %w", c.Index, err)
	}

	recv, err := net.ListenMulticastUDP("udp4", ifi, group)
	if err != nil {
		return nil, fmt.Errorf("join %s on %s: %w", group, c.Name, err)
	}

	// 组播自环：本机发出的包也要能回到本机，否则同机两个实例互相看不见。
	// 实测在 Windows 上这一项是"同机发现能否工作"的唯一开关。
	if err := ipv4.NewPacketConn(recv).SetMulticastLoopback(true); err != nil {
		_ = recv.Close()
		return nil, fmt.Errorf("enable multicast loopback on %s: %w", c.Name, err)
	}

	// 发送端必须是未连接的 socket：已连接的 socket 调 WriteTo 会报
	// "use of WriteTo with pre-connected connection"。
	// 绑定源地址到本网卡，比绑 0.0.0.0 更能把出口锁在这张网卡上。
	send, err := net.ListenUDP("udp4", &net.UDPAddr{IP: c.IP, Port: 0})
	if err != nil {
		_ = recv.Close()
		return nil, fmt.Errorf("open sender on %s: %w", c.Name, err)
	}

	sendPC := ipv4.NewPacketConn(send)

	// TTL=1：不越过本地网段。TTL=0 的组播包根本发不出去。
	if err := sendPC.SetMulticastTTL(1); err != nil {
		_ = send.Close()
		_ = recv.Close()
		return nil, fmt.Errorf("set multicast ttl on %s: %w", c.Name, err)
	}

	// 出口网卡：不设的话系统按路由表挑，多网卡（尤其带 VPN）时大概率选错。
	// Windows 上这一步可能返回 nil 却并不生效，所以失败只记警告。
	if err := sendPC.SetMulticastInterface(ifi); err != nil {
		slog.Warn("beacon: set multicast interface failed", "iface", c.Name, "err", err)
	}

	return &link{ifi: ifi, group: group, recv: recv, send: send}, nil
}

// close 关闭 link 上的两个 socket。
//
// 它会在 ctx 取消时被单独调用，用来把阻塞在 ReadFromUDP 上的 recvLoop 踢醒，
// 因此必须幂等：重复关闭同一个 socket 不能 panic。
func (l *link) close() {
	// 第二次 Close 返回 net.ErrClosed 而不是 panic；这里刻意忽略返回值，
	// 让"幂等"在调用方看来就是"随便调，不用管"。
	_ = l.recv.Close()
	_ = l.send.Close()
}
