package transport

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestEndpointString(t *testing.T) {
	cases := []struct {
		ep   Endpoint
		want string
	}{
		{Endpoint{"tcp", "172.16.181.166:9202"}, "tcp://172.16.181.166:9202"},
		{Endpoint{"tcp6", "[2408:8207::5]:9202"}, "tcp6://[2408:8207::5]:9202"},
	}

	for _, tc := range cases {
		if got := tc.ep.String(); got != tc.want {
			t.Errorf("%+v.String() = %q，期望 %q", tc.ep, got, tc.want)
		}
	}
}

// TestEndpointKeyNormalizes 验证去重键会折叠大小写与空白。
//
// IPv6 的十六进制和主机名都不区分大小写，手输地址里出现大写很常见；不折叠的话
// 同一个地址会被当成两条，界面上就会重复出现同一个节点。
func TestEndpointKeyNormalizes(t *testing.T) {
	a := Endpoint{Network: "TCP", Addr: "  [2408:ABCD::5]:9202 "}
	b := Endpoint{Network: "tcp", Addr: "[2408:abcd::5]:9202"}

	if a.Key() != b.Key() {
		t.Errorf("归一化后应当相等：%q vs %q", a.Key(), b.Key())
	}
}

// TestEndpointKeyKeepsDistinctAddresses 验证不同地址不会被合并成一个。
func TestEndpointKeyKeepsDistinctAddresses(t *testing.T) {
	pairs := [][2]Endpoint{
		{{"tcp", "1.2.3.4:9202"}, {"tcp", "1.2.3.4:9203"}},
		{{"tcp", "1.2.3.4:9202"}, {"tcp6", "1.2.3.4:9202"}},
	}

	for _, p := range pairs {
		if p[0].Key() == p[1].Key() {
			t.Errorf("%+v 与 %+v 不应当有相同的键", p[0], p[1])
		}
	}
}

func TestEndpointValidate(t *testing.T) {
	cases := []struct {
		name    string
		ep      Endpoint
		wantErr error
	}{
		{"正常 IPv4", Endpoint{"tcp", "172.16.181.166:9202"}, nil},
		{"正常 IPv6", Endpoint{"tcp6", "[2408:8207::5]:9202"}, nil},
		{"大写网络名也接受", Endpoint{"TCP", "127.0.0.1:9202"}, nil},
		{"监听用的空主机", Endpoint{"tcp", ":9202"}, nil},
		{"未知网络", Endpoint{"udp", "127.0.0.1:9202"}, ErrUnknownNetwork},
		{"空网络", Endpoint{"", "127.0.0.1:9202"}, ErrUnknownNetwork},
		{"地址为空", Endpoint{"tcp", ""}, ErrInvalidEndpoint},
		{"只有空白", Endpoint{"tcp", "   "}, ErrInvalidEndpoint},
		{"缺少端口", Endpoint{"tcp", "172.16.181.166"}, ErrInvalidEndpoint},
		{"IPv6 缺少方括号", Endpoint{"tcp6", "2408:8207::5:9202"}, ErrInvalidEndpoint},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.ep.Validate()
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("期望通过，实际 %v", err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("期望 %v，实际 %v", tc.wantErr, err)
			}
		})
	}
}

// TestListenReportsActualAddress 验证 Listener.Endpoint 报告的是实际绑定地址。
//
// 请求端口 0 时，请求值和真实端口不是一回事。广播与日志都必须用后者，否则对端
// 会拿着 ":0" 来连你。
func TestListenReportsActualAddress(t *testing.T) {
	ln, err := Listen(Endpoint{Network: NetworkTCP, Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	ep := ln.Endpoint()
	if ep.Network != NetworkTCP {
		t.Errorf("Network = %q，期望 %q", ep.Network, NetworkTCP)
	}
	if _, port, err := net.SplitHostPort(ep.Addr); err != nil || port == "0" {
		t.Fatalf("Endpoint 没有报告真实端口：%q (err=%v)", ep.Addr, err)
	}
	if err := ep.Validate(); err != nil {
		t.Errorf("报告的地址自身应当合法：%v", err)
	}
}

// TestDialAndListenRoundTrip 验证最简单的往返：连上、写、读。
func TestDialAndListenRoundTrip(t *testing.T) {
	ln, err := Listen(Endpoint{Network: NetworkTCP, Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		accepted <- conn
	}()

	conn, err := Dial(ln.Endpoint(), 3*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	select {
	case server := <-accepted:
		defer server.Close()
		if err := server.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatalf("SetReadDeadline: %v", err)
		}
		buf := make([]byte, 4)
		if _, err := io.ReadFull(server, buf); err != nil {
			t.Fatalf("ReadFull: %v", err)
		}
		if string(buf) != "ping" {
			t.Errorf("收到 %q", buf)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("监听端没有接受连接")
	}
}

// TestDialRejectsInvalidEndpoint 验证拨号前就挡住非法地址，而不是丢给 net.Dial。
func TestDialRejectsInvalidEndpoint(t *testing.T) {
	cases := []Endpoint{
		{Network: "udp", Addr: "127.0.0.1:9202"},
		{Network: "tcp", Addr: ""},
		{Network: "tcp", Addr: "127.0.0.1"},
	}

	for _, ep := range cases {
		if _, err := Dial(ep, time.Second); err == nil {
			t.Errorf("%+v 应当被拒绝，却拨号成功了", ep)
		}
	}
}

// TestAcceptAfterCloseFails 验证关闭监听器之后 Accept 会失败而不是永远阻塞。
func TestAcceptAfterCloseFails(t *testing.T) {
	ln, err := Listen(Endpoint{Network: NetworkTCP, Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	if err := ln.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if _, err := ln.Accept(); err == nil {
		t.Fatal("关闭之后 Accept 应当返回错误")
	}
}
