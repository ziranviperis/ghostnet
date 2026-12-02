// Package protocol 定义节点之间交换的消息词汇。
//
// 一条消息由类型与正文组成。类型以一个字节出现在加密帧的帧头里，并作为 AEAD 的
// 附加认证数据参与计算，因此帧类型无法被搬移或改写。
//
// 身份不在消息里。有了会话认证之后，发送者由会话决定，正文里再带一个"我是谁"
// 的字段只会多出一个可以伪造的地方——Message.From 因此改为由接收方在认证之后
// 填入，永远不来自线路。
package protocol

import "strconv"

// Type 是消息的逻辑类型。
//
// 取值直接作为线上帧头的类型字节，所以**已经用掉的数字永远不能重新分配**：旧版本
// 节点会按旧含义解释它们。新增类型只能往后取号。
type Type uint8

const (
	// TypeChat 是聊天正文。
	TypeChat Type = 1

	// TypeGreeting 是 listen / dial 子命令用来探活的消息。
	TypeGreeting Type = 2
)

// String 返回类型的可读名字，用于日志与界面。未登记的类型也会被如实打印，
// 而不是悄悄显示成空字符串。
func (t Type) String() string {
	switch t {
	case TypeChat:
		return "chat"
	case TypeGreeting:
		return "greeting"
	default:
		return "type(" + strconv.Itoa(int(t)) + ")"
	}
}

// Message 是一条消息。
//
// From 是接收方在认证完成后填入的对端 PeerID，不是线路上的字段：加密之后身份由
// 握手证明，代码里不再有任何可以自称的地方。
type Message struct {
	Type Type
	From string
	Body string
}
