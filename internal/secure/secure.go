// Package secure 在一条已建立的连接上完成双向认证、协商会话密钥，并提供加密的
// 消息收发。
//
// 它回答的是「凭什么信」：发现层广播的身份只是一条可以伪造的线索，这里用一条
// 握手同时做到两件事——证明对端确实持有它声称的那个 PeerID 对应的私钥，并协商
// 出一对只属于本次会话的对称密钥。此后每条消息都用 AES-256-GCM 加密，明文不再
// 出现在线路上。
//
// 形状与 TLS 1.3 相同：静态 Ed25519 密钥只用来签名，临时 X25519 密钥负责密钥
// 交换，签名覆盖整段握手记录（transcript），身份与密钥材料因此被绑在一起。
// 区别在于身份是自证的（PeerID = sha256(pubkey)[:16]），不需要 CA。
//
// 为什么不直接拿 Ed25519 公钥做 ECDH：crypto/ecdh 只支持 X25519 等曲线，
// crypto/ed25519 也不提供 Edwards→Montgomery 转换。签名式握手绕开了这个限制，
// 也不需要为身份额外维护一把 X25519 静态密钥。
package secure

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"time"

	"github.com/ziranviperis/ghostnet/internal/identity"
)

const (
	// Version 是本包的会话协议版本。它与发现层的 Version 相互独立：两者会分别
	// 演进，共用一个数字只会在下次改动时被迫一起动。
	//
	// 2 起握手之后要立刻交换 profile 帧。旧版本节点必须在这一步就被拒——否则它会
	// 完成握手，然后我们会把它的聊天帧当成 profile 读，表现为「能连上、消息永远
	// 收不到」，比直接拒绝糟糕得多。
	Version = 2

	// HandshakeTimeout 是整段握手的时限，比连接的 idle timeout 紧得多。
	// 握手阶段每条消息都很便宜，一个连上就不说话的连接不该长期占住 goroutine。
	HandshakeTimeout = 5 * time.Second

	// MaxFrameSize 是单条加密帧的上限，包含 4 字节长度前缀、类型字节与认证标签。
	// 收到超过它的长度字段时必须在分配内存之前拒绝，否则一个 4 字节的恶意长度
	// 就能让对端 OOM。
	MaxFrameSize = 64 << 10
)

// 帧与密钥的长度参数。命名上区分握手的 nonce（16 字节新鲜随机）与 AEAD 的
// nonce（12 字节，由前缀与计数器拼成），两者不是一回事。
const (
	tagSize            = 16 // AES-GCM 认证标签
	keySize            = 32 // AES-256
	aeadNonceSize      = 12 // GCM 的标准 nonce 长度
	noncePrefixSize    = 4  // nonce 的会话前缀长度
	handshakeNonceSize = 16 // 握手中双方各贡献的新鲜随机
)

// 握手失败的具体原因。调用方可以用 errors.Is 区分，测试也依赖它们。
var (
	// ErrVersionMismatch 表示对端的会话版本不可接受。
	ErrVersionMismatch = errors.New("secure: 会话版本不匹配")
	// ErrBadStep 表示握手帧的顺序或类型不对。反射攻击就落在这里：对方把响应方
	// 的帧当成发起方的帧送过来。
	ErrBadStep = errors.New("secure: 握手步骤不符合预期")
	// ErrMalformedHello 表示握手帧里某个字段的长度不对。
	ErrMalformedHello = errors.New("secure: 握手帧字段长度不对")
	// ErrIdentityMismatch 表示对端自称的 ID 与它送来的公钥不自洽。
	ErrIdentityMismatch = errors.New("secure: 身份 ID 与公钥不自洽")
	// ErrSignature 表示握手签名验证失败。
	ErrSignature = errors.New("secure: 握手签名验证失败")
	// ErrUnexpectedPeer 表示对端身份与调用方期望的不符。
	ErrUnexpectedPeer = errors.New("secure: 对端身份不是期望的那一个")
	// ErrAuthFailed 表示收到一条无法解密或已被篡改的消息。
	ErrAuthFailed = errors.New("secure: 消息认证失败")
	// ErrFrameTooLarge 表示帧头声明的长度超出上限。
	ErrFrameTooLarge = errors.New("secure: 帧长度超出上限")
	// ErrHandshakeTooLarge 表示握手帧超过单帧上限。
	ErrHandshakeTooLarge = errors.New("secure: 握手帧过大")
	// ErrProfileTooLarge 表示 profile 帧超过上限。
	ErrProfileTooLarge = errors.New("secure: profile 帧过大")
	// ErrCounterExhausted 表示会话的 nonce 计数器已经用尽。
	ErrCounterExhausted = errors.New("secure: 会话已用尽 nonce 空间")
)

// Conn 是一条已认证、已加密的连接。
//
// 零值不可用，必须由 Dial 或 Accept 产生。对上暴露的身份来自会话本身，不再来自
// 报文正文——这正是加密之后"再没有可以伪造的字段"的落点。
type Conn struct {
	conn net.Conn
	// br 与握手共用同一个 reader。握手可能已经把它读进了内部缓冲区，另建一个
	// bufio.Reader 会把那部分字节吃掉，第一条帧必然错位。
	br *bufio.Reader

	peerID      string
	peerPub     []byte
	peerProfile Profile

	send, recv  cipher.AEAD
	sendPrefix  [noncePrefixSize]byte
	recvPrefix  [noncePrefixSize]byte
	sendCounter uint64
	recvCounter uint64
}

// Dial 在一条已建立的连接上发起握手，认证对端、协商会话密钥并交换档案。
//
// conn 由调用方拨号得到——本包不决定连哪里。expectID 非空时要求对端身份恰好等于
// 它；为空表示"接受对端身份并回报"，手动连接只知道地址，属于后一种。注意空值只
// 表示不限制，不表示没验证：身份自洽仍然由握手保证。
//
// local 是本端要告诉对端的档案（名字与监听地址），在握手成功后立刻加密发出。
func Dial(conn net.Conn, me *identity.Identity, expectID string, local Profile) (*Conn, error) {
	return dial(conn, me, expectID, local, rand.Reader, HandshakeTimeout)
}

// Accept 在一条已接受的连接上回应握手，并交换档案。
func Accept(conn net.Conn, me *identity.Identity, local Profile) (*Conn, error) {
	return accept(conn, me, local, rand.Reader, HandshakeTimeout)
}

// PeerID 返回握手证实的对端身份。它来自"对方能签出正确的名字"，而不是自称。
func (c *Conn) PeerID() string { return c.peerID }

// PeerPublicKey 返回对端公钥的副本。收消息不需要它（AEAD 已经保证完整性），
// 持久化和展示指纹时会用到。
func (c *Conn) PeerPublicKey() []byte {
	return append([]byte(nil), c.peerPub...)
}

// RemoteAddr 返回底层连接的远端地址。
func (c *Conn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }

// Close 关闭底层连接。
func (c *Conn) Close() error { return c.conn.Close() }

// SetWriteDeadline 设置底层连接的写超时。
//
// 握手成功时会清掉自己设的 deadline（见 handshake.go），所以握手之后写第一条帧
// 之前必须重新设一个。暴露在这里而不是要求调用方留着底层 conn：会话一旦建立，
// 上层就不该再持有那条连接——能绕过加密层直接读写它是一个不必要的口子。
func (c *Conn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }

// WriteMessage 加密一条消息并写出。
//
// typ 作为附加认证数据参与计算，因此帧头既不能被搬移也不能被改写：把一条 chat
// 帧的类型换成别的，解密会失败。
func (c *Conn) WriteMessage(typ uint8, body []byte) error {
	if c.sendCounter == math.MaxUint64 {
		// 计数器到顶必须报错。回绕会让同一对密钥重复使用同一个 nonce，
		// 而 GCM 的 nonce 一旦复用，密文就可以被伪造。
		return ErrCounterExhausted
	}

	sealed := c.send.Seal(nil, sessionNonce(c.sendPrefix, c.sendCounter), body, []byte{typ})
	total := 1 + len(sealed)
	if 4+total > MaxFrameSize {
		return ErrFrameTooLarge
	}

	frame := make([]byte, 4, 4+total)
	binary.BigEndian.PutUint32(frame, uint32(total))
	frame = append(frame, typ)
	frame = append(frame, sealed...)

	if _, err := c.conn.Write(frame); err != nil {
		return err
	}
	c.sendCounter++
	return nil
}

// ReadMessage 读取并解密一条消息。
func (c *Conn) ReadMessage() (uint8, []byte, error) {
	if c.recvCounter == math.MaxUint64 {
		return 0, nil, ErrCounterExhausted
	}

	var header [4]byte
	if _, err := io.ReadFull(c.br, header[:]); err != nil {
		return 0, nil, err
	}

	// 先判长度再分配：一个四字节的恶意长度不能变成一次几 GB 的分配。
	total := binary.BigEndian.Uint32(header[:])
	if total < 1+tagSize || int(total) > MaxFrameSize-4 {
		return 0, nil, ErrFrameTooLarge
	}

	frame := make([]byte, total)
	if _, err := io.ReadFull(c.br, frame); err != nil {
		return 0, nil, err
	}

	typ := frame[0]
	body, err := c.recv.Open(nil, sessionNonce(c.recvPrefix, c.recvCounter), frame[1:], frame[:1])
	if err != nil {
		return 0, nil, ErrAuthFailed
	}
	c.recvCounter++
	return typ, body, nil
}

// sessionNonce 由会话前缀与单调计数器拼出 96 位 nonce。
//
// 前缀每个方向各不相同、由握手派生；计数器保证同一对密钥下永不重复。
func sessionNonce(prefix [noncePrefixSize]byte, counter uint64) []byte {
	var n [aeadNonceSize]byte
	copy(n[:noncePrefixSize], prefix[:])
	binary.BigEndian.PutUint64(n[noncePrefixSize:], counter)
	return n[:]
}

// newAEAD 由 32 字节密钥构造 AES-256-GCM。
func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("构造 AES: %w", err)
	}
	return cipher.NewGCM(block)
}

// sessionKeys 是一次握手派生出的全部密钥材料。
//
// i2r 表示「发起方 → 响应方」——跟角色绑定，不跟「我 → 对方」绑定。写成后者会
// 让两端各自用自己的 i2r 加密，然后都解不开对方的消息。
type sessionKeys struct {
	i2r, r2i []byte
	npI, npR [noncePrefixSize]byte
}

// newConn 按本端扮演的角色装配两个方向的 AEAD。
func newConn(conn net.Conn, br *bufio.Reader, peerID string, peerPub []byte, isInitiator bool, ks sessionKeys) (*Conn, error) {
	sendKey, recvKey := ks.r2i, ks.i2r
	sendPrefix, recvPrefix := ks.npR, ks.npI
	if isInitiator {
		sendKey, recvKey = ks.i2r, ks.r2i
		sendPrefix, recvPrefix = ks.npI, ks.npR
	}

	send, err := newAEAD(sendKey)
	if err != nil {
		return nil, err
	}
	recv, err := newAEAD(recvKey)
	if err != nil {
		return nil, err
	}

	return &Conn{
		conn:       conn,
		br:         br,
		peerID:     peerID,
		peerPub:    append([]byte(nil), peerPub...),
		send:       send,
		recv:       recv,
		sendPrefix: sendPrefix,
		recvPrefix: recvPrefix,
	}, nil
}
