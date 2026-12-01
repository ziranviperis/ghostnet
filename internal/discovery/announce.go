package discovery

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ziranviperis/ghostnet/internal/identity"
)

// Announce 是节点在局域网组播中广播的一条“我在这里”提示。
//
// 语义上它只是一条线索，不是信任来源：announce 不带签名，任何能加入组播组的人
// 都可以伪造或重放。收到的一方只能据此认为“某地址声称自己是谁”，真正的身份
// 证明发生在后续的 TCP 握手阶段（Ed25519 挑战应答）。
//
// Pub 的存在不是为了建立信任，而是让接收方在拨号前就知道目标身份的公钥，
// 便于握手时做首次使用即信任（TOFU）的固定。Validate 中对 ID 与 Pub 的
// 一致性校验同样只是完整性检查，不能当作安全边界。
type Announce struct {
	V    int    `json:"v"`    // 协议版本，当前恒为 Version
	ID   string `json:"id"`   // 身份 ID：sha256(Pub) 前 16 字节的 hex，32 个小写字符
	Name string `json:"name"` // 展示用名称，不超过 MaxNameLen 字节，可为空
	Port uint16 `json:"port"` // 对端 TCP 服务端口，不可为 0
	Pub  []byte `json:"pub"`  // Ed25519 公钥，必须恰好 ed25519.PublicKeySize 字节
}

// MaxNameLen 是 Announce.Name 允许的最大字节长度，64 字节约合 21 个汉字。
//
// 它只是单字段的策略上限，整条报文的能力上限是 MaxAnnounceSize：一条满名报文约
// 190 字节，所以 1024 字节的上界是留给后续新增字段的，不是留给更长的名字的。
const MaxNameLen = 64

// NewAnnounce 用给定身份构造一条 announce，填版本、ID 与公钥。
//
// 它只负责填充，不做校验：ID 由公钥派生，所以必然自洽；但 Name 超长或 port 为 0
// 时，返回值仍会被 Validate 拒绝，需要调用方自己收敛输入。
func NewAnnounce(id *identity.Identity, name string, port uint16) Announce {
	pub := id.PublicKey()
	return Announce{
		V:    Version,
		ID:   identity.IDFromPublicKey(pub),
		Name: name,
		Port: port,
		Pub:  append([]byte(nil), pub...),
	}
}

// Validate 检查一条 Announce 是否自洽，且落在本版本可接受的范围内。
//
// 任一项不满足即返回错误：
//
//   - V 必须等于 Version；
//   - Pub 长度必须等于 ed25519.PublicKeySize；
//   - ID 必须是 32 个小写十六进制字符；
//   - ID 必须等于 identity.IDFromPublicKey(Pub)，即与 Pub 自洽；
//   - Port 不可为 0；
//   - len(Name) 不可超过 MaxNameLen。
func (a Announce) Validate() error {
	if a.V != Version {
		return fmt.Errorf("unsupported version: got %d, want %d", a.V, Version)
	}
	if len(a.Pub) != ed25519.PublicKeySize {
		return fmt.Errorf("invalid public key size: got %d, want %d", len(a.Pub), ed25519.PublicKeySize)
	}
	if !isLowerHex32(a.ID) {
		return fmt.Errorf("invalid id: want 32 lowercase hex chars, got %q", a.ID)
	}
	if want := identity.IDFromPublicKey(ed25519.PublicKey(a.Pub)); a.ID != want {
		return fmt.Errorf("id does not match public key: got %q, want %q", a.ID, want)
	}
	if a.Port == 0 {
		return errors.New("port must not be 0")
	}
	if len(a.Name) > MaxNameLen {
		return fmt.Errorf("name too long: got %d bytes, max %d", len(a.Name), MaxNameLen)
	}
	return nil
}

// isLowerHex32 判断 s 是否恰为 32 个小写十六进制字符，即身份 ID 的规范形式。
func isLowerHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Marshal 把 Announce 编码为一条可以放进单个 UDP 数据报的 JSON 字节串。
//
// 编码前先执行 Validate；编码结果超过 MaxAnnounceSize 时返回错误，
// 以保证报文永远不会在发送途中被截断。返回值不含分帧。
func Marshal(a Announce) ([]byte, error) {
	if err := a.Validate(); err != nil {
		return nil, fmt.Errorf("invalid announce: %w", err)
	}

	b, err := json.Marshal(a)
	if err != nil {
		return nil, fmt.Errorf("marshal announce: %w", err)
	}
	if len(b) > MaxAnnounceSize {
		return nil, fmt.Errorf("announce too large: got %d bytes, max %d", len(b), MaxAnnounceSize)
	}
	return b, nil
}

// Unmarshal 解析一条收到的数据报并完成校验。
//
// 输入长度超过 MaxAnnounceSize 时直接拒绝，不进入解码。
// JSON 中出现的未知字段一律忽略，以便旧版本节点能接收新版本报文
// （版本兼容本身仍由 Validate 里的 V 判断把守）。
func Unmarshal(b []byte) (Announce, error) {
	if len(b) > MaxAnnounceSize {
		return Announce{}, fmt.Errorf("announce too large: got %d bytes, max %d", len(b), MaxAnnounceSize)
	}

	var a Announce
	if err := json.Unmarshal(b, &a); err != nil {
		return Announce{}, fmt.Errorf("unmarshal announce: %w", err)
	}
	if err := a.Validate(); err != nil {
		return Announce{}, fmt.Errorf("invalid announce: %w", err)
	}
	return a, nil
}
