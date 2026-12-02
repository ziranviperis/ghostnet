package discovery

import (
	"fmt"
	"net"
)

// Candidate 是一张可以参与局域网发现的网卡，以及在其上选中的地址。
type Candidate struct {
	Name  string // 网卡名，例如 "WLAN"
	Index int    // 网卡索引，对应 net.Interface.Index
	IP    net.IP // 该网卡上选中的 IPv4 地址，非链路本地、非未指定
}

// LocalInterfaces 枚举本机所有“可证伪地可用”的网卡。
//
// 只剔除能够明确判定为不可用的项：网卡未启用、不支持组播、是回环网卡，
// 以及没有任何非链路本地的 IPv4 地址。不做虚拟网卡名字猜测，也不用网段
// 白名单：多发几份报文几乎没有成本，而误杀一张真正需要的网卡（VPN 跑在
// 局域网上、网卡被改名）会静默地让节点失联。
//
// 一台主机有多张可用网卡时全部返回，顺序与 net.Interfaces 一致，调用方应当对每张
// 网卡各发一份 Announce。注意同一节点因此可能从多个地址被听到，如何合并由调用方决定。
//
// 单张网卡取地址失败时跳过该网卡并继续，只有枚举网卡本身失败才返回错误。
func LocalInterfaces() ([]Candidate, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list interfaces: %w", err)
	}

	out := make([]Candidate, 0, len(ifaces))
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			// 单张网卡取地址失败只跳过它：一张网卡故障不该让整轮发现落空。
			continue
		}
		ip, ok := selectIPv4(iface.Flags, addrs)
		if !ok {
			continue
		}
		out = append(out, Candidate{Name: iface.Name, Index: iface.Index, IP: ip})
	}
	return out, nil
}

// LocalIPv6 返回可以对外宣告的 IPv6 地址，去重后返回。
//
// 这里只取**全局单播与唯一本地地址（ULA）**，跳过链路本地。原因是链路本地地址必须
// 带上本机网卡的 zone（`fe80::1%ens33`）才能拨号，而那个 zone 名字只在我这一侧有
// 意义；把它写进档案发给对端，对方拿到的是一串无法使用的地址。
//
// 与 LocalInterfaces 不同，这里不要求网卡支持组播：这个地址只用于被直接拨号，
// 不参与任何广播。
func LocalIPv6() ([]net.IP, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list interfaces: %w", err)
	}

	seen := make(map[string]struct{}, len(ifaces))
	var out []net.IP
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			// 单张网卡取地址失败只跳过它，理由同 LocalInterfaces。
			continue
		}
		for _, ip := range selectIPv6(addrs) {
			if _, dup := seen[ip.String()]; dup {
				continue
			}
			seen[ip.String()] = struct{}{}
			out = append(out, ip)
		}
	}
	return out, nil
}

// selectIPv6 从一张网卡的地址中挑出可宣告的 IPv6 地址。
//
// 跳过：IPv4、链路本地、回环、组播、未指定。addrs 中非 *net.IPNet 的元素直接忽略。
//
// 这是纯函数，只依赖入参，便于用构造出来的地址做表驱动测试。
func selectIPv6(addrs []net.Addr) []net.IP {
	var out []net.IP
	for _, addr := range addrs {
		ipnet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipnet.IP
		if ip.To4() != nil {
			continue // 是 IPv4
		}
		if ip.IsUnspecified() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() {
			continue
		}
		out = append(out, ip)
	}
	return out
}

// selectIPv4 从一张网卡的标志与地址中选出用于发现的那个 IPv4 地址。
//
// 判定顺序：必须启用（FlagUp）、必须支持组播（FlagMulticast）、必须不是
// 回环（FlagLoopback）；随后取第一个满足“IPv4、非链路本地、非未指定”的地址。
// 刻意不排除 FlagPointToPoint，因为点对点网卡同样可能承载局域网流量。
//
// addrs 中非 *net.IPNet 的元素会被跳过。无可用地址时第二个返回值为 false。
//
// 这是纯函数，只依赖入参，便于用构造出来的地址做表驱动测试。
func selectIPv4(flags net.Flags, addrs []net.Addr) (net.IP, bool) {
	if flags&net.FlagUp == 0 || flags&net.FlagMulticast == 0 || flags&net.FlagLoopback != 0 {
		return nil, false
	}

	for _, addr := range addrs {
		ipnet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		ip4 := ipnet.IP.To4()
		if ip4 == nil || ip4.IsLinkLocalUnicast() || ip4.IsUnspecified() {
			continue
		}
		return ip4, true
	}
	return nil, false
}
