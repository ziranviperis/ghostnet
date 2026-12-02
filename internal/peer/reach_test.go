package peer

import (
	"testing"

	"github.com/ziranviperis/ghostnet/internal/transport"
)

func tcp(addr string) transport.Endpoint {
	return transport.Endpoint{Network: transport.NetworkTCP, Addr: addr}
}

// TestReachLabelOutbound 验证出站方向只报实际使用的地址。
//
// 出站时我已经知道自己在连哪儿，再把对端自报的地址叠上去只是噪音。
func TestReachLabelOutbound(t *testing.T) {
	r := Reach{
		Actual:   tcp("172.16.181.166:9202"),
		Declared: []transport.Endpoint{tcp("172.16.181.166:9202")},
	}

	if got, want := r.Label(true), "->172.16.181.166:9202"; got != want {
		t.Errorf("Label(true) = %q，期望 %q", got, want)
	}
}

// TestReachLabelInboundShowsBoth 验证入站方向把两种地址分开显示。
//
// 实际地址是 socket 层的临时源端口，对端自报的是一个未必在听的地址——它们是两件
// 事，混成一句「来自 X」就是在撒谎。
func TestReachLabelInboundShowsBoth(t *testing.T) {
	r := Reach{
		Actual:   tcp("172.16.181.165:60218"),
		Declared: []transport.Endpoint{tcp("172.16.181.165:9101")},
	}

	got := r.Label(false)
	want := "<-172.16.181.165:60218 声明 172.16.181.165:9101"
	if got != want {
		t.Errorf("Label(false) = %q，期望 %q", got, want)
	}
}

// TestReachLabelInboundWithoutDeclared 验证对端没有自报地址时只显示实际地址。
func TestReachLabelInboundWithoutDeclared(t *testing.T) {
	r := Reach{Actual: tcp("172.16.181.165:60218")}

	if got, want := r.Label(false), "<-172.16.181.165:60218"; got != want {
		t.Errorf("Label(false) = %q，期望 %q", got, want)
	}
}

// TestReachLabelEmpty 验证没有地址时返回空串，调用方据此决定不渲染那一段。
func TestReachLabelEmpty(t *testing.T) {
	var r Reach
	if got := r.Label(true); got != "" {
		t.Errorf("空 Reach 的 Label 应当为空，实际 %q", got)
	}
}
