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
