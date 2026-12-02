package peer

import (
	"strings"

	"github.com/ziranviperis/ghostnet/internal/transport"
)

// Reach 描述一次会话是怎么到达对端的。
//
// 两个字段必须分开对待：
//
//   - Actual 是这条连接**实际使用**的地址。出站是拨通的那一个；入站是 socket 层的
//     对端源地址，也就是临时端口，不是它的监听端口。
//   - Declared 是对端在加密档案里**自报**的监听地址。
//
// 握手证明的是身份，不是地址——对端完全可以在档案里写一个它并不在听的地址。所以
// 界面上不能把它们混成一句「来自 X」：Actual 是观测，Declared 是声明。
type Reach struct {
	Actual   transport.Endpoint
	Declared []transport.Endpoint
}

// Label 返回一行用于展示的简短描述。
//
// outbound 决定箭头方向：出站是我连过去的，入站是它连过来的。
func (r Reach) Label(outbound bool) string {
	if r.Actual.Addr == "" {
		return ""
	}

	arrow := "<-"
	if outbound {
		arrow = "->"
	}
	out := arrow + r.Actual.Addr

	// 出站方向不展示对端自报的地址：那个方向我已经知道自己在连哪儿，多写一句只是噪音。
	if outbound || len(r.Declared) == 0 {
		return out
	}

	addrs := make([]string, 0, len(r.Declared))
	for _, ep := range r.Declared {
		addrs = append(addrs, ep.Addr)
	}
	return out + " 声明 " + strings.Join(addrs, ",")
}
