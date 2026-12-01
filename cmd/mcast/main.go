package main

import (
	"fmt"
	"net"
	"time"
)

// getNetInterfaces 遍历并打印可用于组播的网卡名与非链路本地 IPv4 地址。
func getNetInterfaces() {
	ifaces, err := net.Interfaces()
	if err != nil {
		panic(err)
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		if iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		if iface.Flags&net.FlagLoopback != 0 {
			continue
		}

		// ── 第二关：地址（仍在外层循环体内）──
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}

		var ipv4 net.IP
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil {
				continue
			}
			if ip4.IsLinkLocalUnicast() {
				continue
			}
			ipv4 = ip4
			break // 找到一个就够了
		}

		if ipv4 == nil {
			continue
		}

		fmt.Println(iface.Name, ipv4) // ← 全过滤完才输出
	}
}

// main 演示在指定网卡上加入组播组并收发一条 UDP 消息。
func main() {
	ifi, err := net.InterfaceByName("WLAN")
	if err != nil {
		fmt.Println("InterfaceByName failed:", err)
		return
	}
	group := &net.UDPAddr{
		IP:   net.IPv4(239, 255, 42, 42),
		Port: 9999,
	}
	recv, err := net.ListenMulticastUDP("udp4", ifi, group)
	defer recv.Close()
	localAddr := &net.UDPAddr{IP: net.ParseIP("192.168.46.101")}
	send, err := net.DialUDP("udp4", localAddr, group)

	send.Write([]byte("hello multicast"))

	recv.SetReadDeadline(time.Now().Add(3 * time.Second))

	buf := make([]byte, 1024)
	n, src, err := recv.ReadFromUDP(buf)
	if err != nil {
		fmt.Println("ReadFromUDP failed:", err)
	}
	fmt.Println("收到", n, "字节 from", src, ":", string(buf[:n]))
}
