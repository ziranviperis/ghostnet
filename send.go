package main

import (
	"fmt"
	"net"
	"time"

	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/protocol"
)

// 出站连接的超时：局域网里对端应该秒回，3 秒不通就是真不通。
const (
	dialTimeout  = 3 * time.Second
	writeTimeout = 3 * time.Second
)

// sender 是投递一条聊天消息的唯一实现：拨号、超时、写帧都封在这里。
//
// 两个前端（行式 REPL 与全屏界面）都通过注入的函数值调用它，UI 包因此不再接触
// net.Dial，也不接触将来的 internal/secure。加密与手动连接只需要改这一处，
// 不会出现两份需要同步的密码学代码。
type sender struct {
	me *identity.Identity
}

// Send 用一次短连接把 body 投递给 to，发完即关。
//
// 每条消息单独建连：MVP 阶段不维护连接池，也就不需要处理重连、心跳、对端掉线。
// 局域网里多一次握手的开销可以忽略。
//
// 拨号失败的错误带上了目标地址——调用方只把它当一行提示展示，地址在这个位置
// 比在调用方拼更省事。
func (s sender) Send(to peer.Peer, body string) error {
	conn, err := net.DialTimeout("tcp", to.Addr, dialTimeout)
	if err != nil {
		return fmt.Errorf("连不上 %s（%v）", to.Addr, err)
	}
	defer conn.Close()

	if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}

	return protocol.WriteMessage(conn, protocol.Message{
		Type: "chat",
		From: s.me.ID(),
		Body: body,
	})
}
