package discovery

import (
	"net"
	"testing"
)

// ipv4Net 造一个 *net.IPNet，用于构造表驱动用例。
func ipv4Net(ip string, bits int) *net.IPNet {
	return &net.IPNet{IP: net.ParseIP(ip), Mask: net.CIDRMask(bits, 32)}
}

// TestSelectIPv4 逐条验证筛选规则：网卡标志、地址类型、以及多地址时的选取结果。
func TestSelectIPv4(t *testing.T) {
	const good = net.FlagUp | net.FlagMulticast

	tests := []struct {
		name  string
		flags net.Flags
		addrs []net.Addr
		want  string // 期望选中的 IPv4；留空表示期望不选中任何地址
	}{
		{
			name:  "启用且支持组播的私有地址",
			flags: good,
			addrs: []net.Addr{ipv4Net("192.168.1.7", 24)},
			want:  "192.168.1.7",
		},
		{
			name:  "网卡未启用",
			flags: net.FlagMulticast,
			addrs: []net.Addr{ipv4Net("192.168.1.7", 24)},
		},
		{
			name:  "网卡不支持组播",
			flags: net.FlagUp,
			addrs: []net.Addr{ipv4Net("192.168.1.7", 24)},
		},
		{
			name:  "回环网卡",
			flags: good | net.FlagLoopback,
			addrs: []net.Addr{ipv4Net("127.0.0.1", 8)},
		},
		{
			name:  "点对点网卡仍然可用",
			flags: good | net.FlagPointToPoint,
			addrs: []net.Addr{ipv4Net("10.8.0.2", 24)},
			want:  "10.8.0.2",
		},
		{
			name:  "没有任何地址",
			flags: good,
			addrs: nil,
		},
		{
			name:  "只有链路本地地址",
			flags: good,
			addrs: []net.Addr{ipv4Net("169.254.10.20", 16)},
		},
		{
			name:  "只有 IPv6 地址",
			flags: good,
			addrs: []net.Addr{&net.IPNet{IP: net.ParseIP("fd00::1"), Mask: net.CIDRMask(64, 128)}},
		},
		{
			name:  "只有未指定地址",
			flags: good,
			addrs: []net.Addr{ipv4Net("0.0.0.0", 0)},
		},
		{
			name:  "跳过非 IPNet 的地址",
			flags: good,
			addrs: []net.Addr{&net.IPAddr{IP: net.ParseIP("192.168.1.7")}, ipv4Net("10.0.0.5", 8)},
			want:  "10.0.0.5",
		},
		{
			name:  "多个可用地址取第一个",
			flags: good,
			addrs: []net.Addr{ipv4Net("169.254.10.20", 16), ipv4Net("10.0.0.5", 8), ipv4Net("192.168.1.7", 24)},
			want:  "10.0.0.5",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ip, ok := selectIPv4(tc.flags, tc.addrs)
			if tc.want == "" {
				if ok {
					t.Fatalf("selectIPv4() = %v, want no selection", ip)
				}
				return
			}
			if !ok {
				t.Fatalf("selectIPv4() = no selection, want %s", tc.want)
			}
			if !ip.Equal(net.ParseIP(tc.want)) {
				t.Errorf("selectIPv4() = %v, want %s", ip, tc.want)
			}
		})
	}
}

// addrsContainIP 判断 ip 是否出现在 addrs 的 *net.IPNet 元素中。
func addrsContainIP(addrs []net.Addr, ip net.IP) bool {
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// TestLocalInterfaces 冒烟验证：不报错，且每个候选都是可用的 IPv4 地址。
// 断言刻意宽松：这台机器可能一张可用网卡都没有，不能要求结果非空。
func TestLocalInterfaces(t *testing.T) {
	got, err := LocalInterfaces()
	if err != nil {
		t.Fatalf("LocalInterfaces: %v", err)
	}

	for _, c := range got {
		switch {
		case c.IP == nil:
			t.Errorf("%s: IP 为 nil", c.Name)
			continue
		case c.IP.To4() == nil:
			t.Errorf("%s: IP %v 不是 IPv4", c.Name, c.IP)
			continue
		case c.IP.IsLoopback():
			t.Errorf("%s: IP %v 是回环地址", c.Name, c.IP)
			continue
		case c.IP.IsLinkLocalUnicast():
			t.Errorf("%s: IP %v 是链路本地地址", c.Name, c.IP)
			continue
		case c.IP.IsUnspecified():
			t.Errorf("%s: IP %v 是未指定地址", c.Name, c.IP)
			continue
		}

		// Index 是调用方后续 ListenMulticastUDP 的关键输入，必须能反查回同一张网卡；
		// 否则组播会绑定到错误的接口上，而失败是静默的。
		ifi, err := net.InterfaceByIndex(c.Index)
		if err != nil {
			t.Errorf("%s: Index %d 无法反查: %v", c.Name, c.Index, err)
			continue
		}
		if ifi.Name != c.Name {
			t.Errorf("Name = %q，但 Index %d 对应 %q", c.Name, c.Index, ifi.Name)
			continue
		}

		// 选中的地址必须真的配置在这张网卡上，否则发出的 announce 会声明一个
		// 本机并不拥有的源地址。
		addrs, err := ifi.Addrs()
		if err != nil {
			t.Logf("%s: 取地址失败，跳过 IP 归属校验: %v", c.Name, err)
			continue
		}
		if !addrsContainIP(addrs, c.IP) {
			t.Errorf("%s: IP %v 不在该网卡的地址列表中", c.Name, c.IP)
		}
	}
	t.Logf("本机可用网卡 %d 张：%v", len(got), got)
}

// TestSelectIPv6 验证只挑可宣告的 IPv6 地址。
//
// 链路本地必须排除：它需要带上本机网卡的 zone 才能拨号，而 zone 名字只在我这一侧
// 有意义，发给对端等于给一串废地址。
func TestSelectIPv6(t *testing.T) {
	v6Net := func(s string) *net.IPNet {
		ip := net.ParseIP(s)
		if ip == nil {
			t.Fatalf("解析 %q 失败", s)
		}
		bits := 128
		if ip.To4() != nil {
			bits = 32
		}
		return &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)}
	}

	cases := []struct {
		name  string
		addrs []net.Addr
		want  []string
	}{
		{
			name:  "全局单播可取",
			addrs: []net.Addr{v6Net("2408:8207::5")},
			want:  []string{"2408:8207::5"},
		},
		{
			name:  "唯一本地地址可取",
			addrs: []net.Addr{v6Net("fd00::165")},
			want:  []string{"fd00::165"},
		},
		{
			name:  "链路本地被排除",
			addrs: []net.Addr{v6Net("fe80::1")},
			want:  nil,
		},
		{
			name:  "回环被排除",
			addrs: []net.Addr{v6Net("::1")},
			want:  nil,
		},
		{
			name:  "未指定被排除",
			addrs: []net.Addr{v6Net("::")},
			want:  nil,
		},
		{
			name:  "IPv4 被排除",
			addrs: []net.Addr{v6Net("172.16.181.165")},
			want:  nil,
		},
		{
			name:  "混合时只留可宣告的",
			addrs: []net.Addr{v6Net("fe80::1"), v6Net("fd00::165"), v6Net("2408:8207::5")},
			want:  []string{"fd00::165", "2408:8207::5"},
		},
		{
			name:  "非 IPNet 被跳过",
			addrs: []net.Addr{&net.IPAddr{IP: net.ParseIP("fd00::1")}},
			want:  nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := selectIPv6(tc.addrs)
			if len(got) != len(tc.want) {
				t.Fatalf("得到 %v，期望 %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i].String() != tc.want[i] {
					t.Errorf("第 %d 个是 %s，期望 %s", i, got[i], tc.want[i])
				}
			}
		})
	}
}
