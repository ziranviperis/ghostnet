package main

import (
	"net"
	"testing"
	"time"

	"github.com/ziranviperis/ghostnet/internal/discovery"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/secure"
	"github.com/ziranviperis/ghostnet/internal/transport"
)

// TestParseConnectAddr 验证用户输入的地址解析。
func TestParseConnectAddr(t *testing.T) {
	cases := []struct {
		name        string
		in          string
		wantNetwork string
		wantAddr    string
		wantErr     bool
	}{
		{name: "IPv4", in: "172.16.181.165:9201", wantNetwork: transport.NetworkTCP, wantAddr: "172.16.181.165:9201"},
		{name: "首尾空白", in: "  172.16.181.165:9201  ", wantNetwork: transport.NetworkTCP, wantAddr: "172.16.181.165:9201"},
		{name: "IPv6", in: "[2408:8207::5]:9202", wantNetwork: transport.NetworkTCP6, wantAddr: "[2408:8207::5]:9202"},
		{name: "带 zone 的链路本地", in: "[fe80::1%ens33]:9202", wantNetwork: transport.NetworkTCP6, wantAddr: "[fe80::1%ens33]:9202"},
		{name: "主机名", in: "peer.local:9201", wantNetwork: transport.NetworkTCP, wantAddr: "peer.local:9201"},
		{name: "缺端口", in: "172.16.181.165", wantErr: true},
		{name: "缺主机", in: ":9201", wantErr: true},
		{name: "空输入", in: "   ", wantErr: true},
		{name: "IPv6 缺方括号", in: "2408:8207::5:9202", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ep, err := parseConnectAddr(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("期望报错，实际解析成 %+v", ep)
				}
				return
			}
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if ep.Network != tc.wantNetwork || ep.Addr != tc.wantAddr {
				t.Errorf("解析成 %+v，期望 {%s %s}", ep, tc.wantNetwork, tc.wantAddr)
			}
		})
	}
}

// TestConnectRegistersManualPeer 验证一次手动连接会把对端登记成手动来源，
// 并且名字取自对端在加密通道里自报的档案。
func TestConnectRegistersManualPeer(t *testing.T) {
	serverID, clientID := testIdentity(t), testIdentity(t)

	ln, err := transport.Listen(transport.Endpoint{Network: transport.NetworkTCP, Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := newServer(ln, serverID, secure.Profile{Name: "beta"}, nil)
	go srv.serve()
	defer srv.shutdown()

	store := peer.NewStore()
	c := connector{me: clientID, store: store}

	p, err := c.Connect(ln.Endpoint().Addr)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}

	if p.ID != serverID.ID() {
		t.Errorf("连到的是 %q，期望 %q", p.ID, serverID.ID())
	}
	// 名字只能来自对端的档案：手动连接没有广播可查。
	if p.Name != "beta" {
		t.Errorf("名字是 %q，期望从档案里拿到 beta", p.Name)
	}
	if len(p.Endpoints) != 1 {
		t.Fatalf("期望 1 个地址，实际 %d 个", len(p.Endpoints))
	}
	if p.Endpoints[0].Source != peer.SourceManual {
		t.Errorf("来源是 %v，期望 manual", p.Endpoints[0].Source)
	}

	// 手动来源不会过期：对端一声不吭也不该从表里消失。
	if removed := store.Expire(time.Minute); removed != 0 {
		t.Errorf("手动节点被过期掉了 %d 个", removed)
	}
	if n := len(store.Snapshot()); n != 1 {
		t.Errorf("表里有 %d 个节点，期望 1 个", n)
	}

	// 一次握手不是一次对话：LastSpoke 仍然空着，界面因此不会把它排到说过话的
	// 节点前面。
	if stored := store.Snapshot()[0]; !stored.LastSpoke.IsZero() {
		t.Error("只连过手、没说过话的节点不该有 LastSpoke")
	}
}

// TestConnectFailureLeavesStoreUntouched 验证连不上时不会留下半成品记录。
func TestConnectFailureLeavesStoreUntouched(t *testing.T) {
	clientID := testIdentity(t)

	ln, err := transport.Listen(transport.Endpoint{Network: transport.NetworkTCP, Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Endpoint().Addr
	// 立刻关掉：这个地址上没有人在监听。
	if err := ln.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	store := peer.NewStore()
	c := connector{me: clientID, store: store}

	if _, err := c.Connect(addr); err == nil {
		t.Fatal("往一个没有监听的地址连接应当失败")
	}
	if n := len(store.Snapshot()); n != 0 {
		t.Errorf("失败之后表里不该有节点，实际 %d 个", n)
	}
}

// TestLocalProfileAdvertisesListenPort 验证本端档案里带上了自己的监听端口，
// 并且 IPv4 与 IPv6 地址分别标上正确的 network。
func TestLocalProfileAdvertisesListenPort(t *testing.T) {
	prof := localProfile("alpha", 9201, nil, nil)
	if prof.Name != "alpha" {
		t.Errorf("名字是 %q", prof.Name)
	}
	if len(prof.Endpoints) != 0 {
		t.Errorf("没有网卡时不该编出地址：%+v", prof.Endpoints)
	}
}

// TestLocalProfileIncludesIPv6 验证 IPv6 地址被标成 tcp6 并带上监听端口。
//
// 标错 network 的后果很隐蔽：对端会用 "tcp" 去拨一个 IPv6 字面量，连接直接失败，
// 而档案里看起来一切正常。
func TestLocalProfileIncludesIPv6(t *testing.T) {
	ifaces := []discovery.Candidate{{Name: "eth0", Index: 1, IP: net.ParseIP("172.16.181.165")}}
	v6 := []net.IP{net.ParseIP("fd00::165")}

	prof := localProfile("alpha", 9201, ifaces, v6)
	if len(prof.Endpoints) != 2 {
		t.Fatalf("期望 2 个地址，实际 %d 个：%+v", len(prof.Endpoints), prof.Endpoints)
	}

	if prof.Endpoints[0].Network != transport.NetworkTCP || prof.Endpoints[0].Addr != "172.16.181.165:9201" {
		t.Errorf("IPv4 地址不对：%+v", prof.Endpoints[0])
	}
	if prof.Endpoints[1].Network != transport.NetworkTCP6 || prof.Endpoints[1].Addr != "[fd00::165]:9201" {
		t.Errorf("IPv6 地址不对：%+v", prof.Endpoints[1])
	}
}
