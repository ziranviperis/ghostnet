package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/protocol"
	"github.com/ziranviperis/ghostnet/internal/secure"
	"github.com/ziranviperis/ghostnet/internal/transport"
)

// 出站连接的超时：局域网里对端应该秒回，3 秒不通就是真不通。
const (
	dialTimeout  = 3 * time.Second
	writeTimeout = 3 * time.Second
)

// sender 是投递一条聊天消息的唯一实现：拨号、握手、加密、写帧都封在这里。
//
// 两个前端（行式 REPL 与全屏界面）都通过注入的函数值调用它，UI 包因此既不接触
// net.Dial，也不接触 internal/secure。
type sender struct {
	me *identity.Identity
}

// Send 用一次短连接把 body 投递给 to，发完即关。
//
// 每条消息单独建连：MVP 阶段不维护连接池，也就不需要处理重连、心跳、对端掉线。
// 代价是每条消息多一次 1.5 RTT 的握手，局域网里可以忽略。
//
// 身份由握手证明，而不是由报文自称：to.ID 来自发现层那条自洽的 announce，
// 握手会验证对端确实持有对应私钥；对不上就整条投递失败。
func (s sender) Send(to peer.Peer, body string) error {
	// 一个节点可能挂着多个地址，这里取当前优先级最高的那个。
	// 逐个尝试 + 失败退避是下一步的事（见 docs/m2-design.md 2.4）。
	ep, ok := to.Primary()
	if !ok {
		return errors.New("这个节点没有可用地址")
	}

	conn, err := transport.Dial(ep.Endpoint, dialTimeout)
	if err != nil {
		return fmt.Errorf("连不上 %s（%v）", ep, err)
	}
	defer conn.Close()

	// to.ID 为空时表示接受对端身份（手动连接的情形）；非空则要求完全匹配。
	sc, err := secure.Dial(conn, s.me, to.ID)
	if err != nil {
		return fmt.Errorf("与 %s 认证失败（%v）", ep, err)
	}
	defer sc.Close()

	// 握手结束时清掉了它自己的 deadline，写这条消息得自己再设一个。
	if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return fmt.Errorf("设置写超时: %w", err)
	}

	return sc.WriteMessage(uint8(protocol.TypeChat), []byte(body))
}
