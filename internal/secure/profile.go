package secure

import (
	"encoding/json"
	"fmt"
	"slices"
)

// typeProfile 是会话层保留的帧类型：握手之后、任何业务帧之前，双方各发一帧。
// 业务帧类型从 1 开始，见 internal/protocol。
const typeProfile uint8 = 0

// MaxProfileSize 是 profile 帧的上限。档案只有名字和几个地址，4 KiB 极其宽松；
// 卡这个上限是为了不让对端用一帧巨大的 profile 撑爆内存。
const MaxProfileSize = 4 << 10

// ProfileEndpoint 是对端自报的一个监听地址。
//
// 注意它**只是自报**：握手证明的是身份，不是地址。对端完全可以在这里写一个它
// 并不在听的地址，所以界面上必须把它和「我实际连上的地址」分开显示。
type ProfileEndpoint struct {
	Network string `json:"network"`
	Addr    string `json:"addr"`
}

// Profile 是会话建立时双方互发的档案。
//
// 它解决两件手工连接和入站方向绕不开的事：对方叫什么名字，以及对方自报在哪些
// 地址上监听。后者是入站方向唯一能拿到有意义地址的途径——socket 层只看得到对端
// 的临时源端口。
type Profile struct {
	Name      string            `json:"name"`
	Endpoints []ProfileEndpoint `json:"endpoints"`
}

// PeerProfile 返回对端自报的档案。
func (c *Conn) PeerProfile() Profile {
	p := c.peerProfile
	p.Endpoints = slices.Clone(p.Endpoints)
	return p
}

// exchangeProfile 与对端交换档案。
//
// 两边都是"先写自己的，再读对方的"。两次写都在 TCP 缓冲里完成，不会互等，因此
// 这一步不额外增加 RTT；反过来说，如果实现成"等对端先发再发"，两边就会死锁。
func (c *Conn) exchangeProfile(local Profile) error {
	body, err := json.Marshal(local)
	if err != nil {
		return fmt.Errorf("编码 profile: %w", err)
	}
	if len(body) > MaxProfileSize {
		return ErrProfileTooLarge
	}

	if err := c.WriteMessage(typeProfile, body); err != nil {
		return fmt.Errorf("发送 profile: %w", err)
	}

	typ, raw, err := c.ReadMessage()
	if err != nil {
		return fmt.Errorf("读取 profile: %w", err)
	}
	if typ != typeProfile {
		return fmt.Errorf("%w: 期望 profile 帧，收到类型 %d", ErrBadStep, typ)
	}
	if len(raw) > MaxProfileSize {
		return ErrProfileTooLarge
	}

	var peer Profile
	if err := json.Unmarshal(raw, &peer); err != nil {
		return fmt.Errorf("解析 profile: %w", err)
	}
	c.peerProfile = peer
	return nil
}
