package secure

import (
	"bufio"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/ziranviperis/ghostnet/internal/identity"
)

// transcriptLabel 把本协议的 transcript 与其它任何哈希输入隔开。
const transcriptLabel = "GHostNet-session"

// maxHandshakeFrame 是单帧握手 JSON 的上限。握手帧只有固定几个字段，
// 4 KiB 已经极其宽松。
const maxHandshakeFrame = 4 << 10

const (
	stepHello    = "hello"
	stepHelloAck = "helloAck"
	stepFinish   = "finish"
)

// helloFrame 是握手的前两帧：发起方的 hello 与响应方的 helloAck。两者字段相同，
// 靠 Step 区分，helloAck 额外带签名。
//
// Pub 必须随帧一起传，不能只给 ID：响应方验签需要对方的公钥，而手动连接、或者
// 首次遇到某个节点时，本地根本没有可查的节点表。
type helloFrame struct {
	Step  string `json:"step"`
	V     int    `json:"v"`
	ID    string `json:"id"`
	Pub   []byte `json:"pub"`
	Eph   []byte `json:"eph"`
	Nonce []byte `json:"nonce"`
	Sig   []byte `json:"sig,omitempty"`
}

// finishFrame 是第三帧：发起方对响应方的确认。
type finishFrame struct {
	Step string `json:"step"`
	Sig  []byte `json:"sig"`
}

// dial 是 Dial 的实现，多了可注入的随机源与时限。
//
// A 是发起方：先发 hello，验证 helloAck 之后才发出自己的签名。顺序不能反——
// 在验证对端之前不交出任何可用于证明身份的东西。
func dial(conn net.Conn, me *identity.Identity, expectID string, local Profile, rnd io.Reader, timeout time.Duration) (*Conn, error) {
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return nil, fmt.Errorf("设置握手时限: %w", err)
	}
	br := bufio.NewReader(conn)

	eph, nonce, err := newEphemeral(rnd)
	if err != nil {
		return nil, err
	}

	if err := writeJSON(conn, helloFrame{
		Step:  stepHello,
		V:     Version,
		ID:    me.ID(),
		Pub:   me.PublicKey(),
		Eph:   eph.PublicKey().Bytes(),
		Nonce: nonce,
	}); err != nil {
		return nil, fmt.Errorf("发送 hello: %w", err)
	}

	var ack helloFrame
	if err := readJSON(br, &ack); err != nil {
		return nil, fmt.Errorf("读取 helloAck: %w", err)
	}
	if ack.Step != stepHelloAck {
		return nil, fmt.Errorf("%w: 期望 %q，收到 %q", ErrBadStep, stepHelloAck, ack.Step)
	}
	if err := checkHello(ack); err != nil {
		return nil, err
	}

	th := transcriptOf(Version,
		me.PublicKey(), ack.Pub,
		eph.PublicKey().Bytes(), ack.Eph,
		nonce, ack.Nonce)

	if !identity.Verify(ed25519.PublicKey(ack.Pub), th, ack.Sig) {
		return nil, ErrSignature
	}
	if expectID != "" && expectID != ack.ID {
		return nil, fmt.Errorf("%w: 收到 %q，期望 %q", ErrUnexpectedPeer, ack.ID, expectID)
	}

	ks, err := agreeKeys(eph, ack.Eph, nonce, ack.Nonce, th)
	if err != nil {
		return nil, err
	}

	if err := writeJSON(conn, finishFrame{Step: stepFinish, Sig: me.Sign(th)}); err != nil {
		return nil, fmt.Errorf("发送 finish: %w", err)
	}

	c, err := newConn(conn, br, ack.ID, ack.Pub, true, ks)
	if err != nil {
		return nil, err
	}
	// 交换档案仍算会话建立的一部分，所以在清除握手时限之前做。
	if err := c.exchangeProfile(local); err != nil {
		return nil, err
	}

	// 会话已经建立，时限到此为止，之后由调用方决定（服务端会设自己的 idle timeout）。
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return nil, fmt.Errorf("清除握手时限: %w", err)
	}
	return c, nil
}

// accept 是 Accept 的实现，多了可注入的随机源与时限。
//
// B 是响应方：先收 hello，再回带签名的 helloAck，最后验证对方的 finish。
func accept(conn net.Conn, me *identity.Identity, local Profile, rnd io.Reader, timeout time.Duration) (*Conn, error) {
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return nil, fmt.Errorf("设置握手时限: %w", err)
	}
	br := bufio.NewReader(conn)

	var hello helloFrame
	if err := readJSON(br, &hello); err != nil {
		return nil, fmt.Errorf("读取 hello: %w", err)
	}
	if hello.Step != stepHello {
		return nil, fmt.Errorf("%w: 期望 %q，收到 %q", ErrBadStep, stepHello, hello.Step)
	}
	if err := checkHello(hello); err != nil {
		return nil, err
	}

	eph, nonce, err := newEphemeral(rnd)
	if err != nil {
		return nil, err
	}

	th := transcriptOf(Version,
		hello.Pub, me.PublicKey(),
		hello.Eph, eph.PublicKey().Bytes(),
		hello.Nonce, nonce)

	if err := writeJSON(conn, helloFrame{
		Step:  stepHelloAck,
		V:     Version,
		ID:    me.ID(),
		Pub:   me.PublicKey(),
		Eph:   eph.PublicKey().Bytes(),
		Nonce: nonce,
		Sig:   me.Sign(th),
	}); err != nil {
		return nil, fmt.Errorf("发送 helloAck: %w", err)
	}

	var fin finishFrame
	if err := readJSON(br, &fin); err != nil {
		return nil, fmt.Errorf("读取 finish: %w", err)
	}
	if fin.Step != stepFinish {
		return nil, fmt.Errorf("%w: 期望 %q，收到 %q", ErrBadStep, stepFinish, fin.Step)
	}
	if !identity.Verify(ed25519.PublicKey(hello.Pub), th, fin.Sig) {
		return nil, ErrSignature
	}

	ks, err := agreeKeys(eph, hello.Eph, hello.Nonce, nonce, th)
	if err != nil {
		return nil, err
	}

	c, err := newConn(conn, br, hello.ID, hello.Pub, false, ks)
	if err != nil {
		return nil, err
	}
	if err := c.exchangeProfile(local); err != nil {
		return nil, err
	}

	if err := conn.SetDeadline(time.Time{}); err != nil {
		return nil, fmt.Errorf("清除握手时限: %w", err)
	}
	return c, nil
}

// newEphemeral 生成一次性的 X25519 密钥与握手用的新鲜随机。
func newEphemeral(rnd io.Reader) (*ecdh.PrivateKey, []byte, error) {
	eph, err := ecdh.X25519().GenerateKey(rnd)
	if err != nil {
		return nil, nil, fmt.Errorf("生成临时密钥: %w", err)
	}
	nonce := make([]byte, handshakeNonceSize)
	if _, err := io.ReadFull(rnd, nonce); err != nil {
		return nil, nil, fmt.Errorf("生成握手随机: %w", err)
	}
	return eph, nonce, nil
}

// checkHello 校验一帧 hello 或 helloAck 是否自洽、是否落在本版本可接受的范围内。
//
// ID 与公钥的一致性是这里的重点：报文里自称的 ID 单独看毫无意义，只有"这个 ID
// 确实是这串公钥的哈希"才让公钥成为自证的身份。规则与 discovery.Announce.Validate
// 完全一致。
func checkHello(f helloFrame) error {
	if f.V != Version {
		return fmt.Errorf("%w: 收到 %d，期望 %d", ErrVersionMismatch, f.V, Version)
	}
	if len(f.Pub) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: 公钥 %d 字节，期望 %d", ErrMalformedHello, len(f.Pub), ed25519.PublicKeySize)
	}
	if len(f.Eph) != 32 {
		return fmt.Errorf("%w: 临时公钥 %d 字节，期望 32", ErrMalformedHello, len(f.Eph))
	}
	if len(f.Nonce) != handshakeNonceSize {
		return fmt.Errorf("%w: nonce %d 字节，期望 %d", ErrMalformedHello, len(f.Nonce), handshakeNonceSize)
	}
	if want := identity.IDFromPublicKey(ed25519.PublicKey(f.Pub)); f.ID != want {
		return fmt.Errorf("%w: 收到 %q，公钥派生 %q", ErrIdentityMismatch, f.ID, want)
	}
	return nil
}

// transcriptOf 计算双方共同签署的握手摘要。
//
// 输入全部定长：label(16) ‖ v(1) ‖ pubA(32) ‖ pubB(32) ‖ ephA(32) ‖ ephB(32) ‖
// nonceA(16) ‖ nonceB(16)，共 177 字节，因此不需要长度前缀也不会歧义。顺序恒定，
// A 的内容永远在前——写成"我的在前"会让两端算出不同的值，而症状只是解密失败。
//
// 每一段的职责：临时公钥给出前向保密与新鲜密钥材料，nonce 让整段握手无法重放，
// 公钥绑死身份，版本挡降级，固定的角色顺序挡反射。
func transcriptOf(v int, pubA, pubB, ephA, ephB, nonceA, nonceB []byte) []byte {
	h := sha256.New()
	h.Write([]byte(transcriptLabel))
	h.Write([]byte{byte(v)})
	h.Write(pubA)
	h.Write(pubB)
	h.Write(ephA)
	h.Write(ephB)
	h.Write(nonceA)
	h.Write(nonceB)
	return h.Sum(nil)
}

// agreeKeys 做临时 ECDH，并按 i2r / r2i 两个方向派生密钥与 nonce 前缀。
//
// 派生结果里揉进了 transcript 摘要：会话密钥因此与双方身份、本次的临时公钥和
// nonce 绑定，而不只是与共享秘密有关。
func agreeKeys(eph *ecdh.PrivateKey, peerEphBytes, nonceA, nonceB, th []byte) (sessionKeys, error) {
	var ks sessionKeys

	peerEph, err := ecdh.X25519().NewPublicKey(peerEphBytes)
	if err != nil {
		return ks, fmt.Errorf("%w: 临时公钥无效", ErrMalformedHello)
	}
	shared, err := eph.ECDH(peerEph)
	if err != nil {
		return ks, fmt.Errorf("计算共享密钥: %w", err)
	}

	salt := make([]byte, 0, len(nonceA)+len(nonceB))
	salt = append(salt, nonceA...)
	salt = append(salt, nonceB...)

	prk, err := hkdf.Extract(sha256.New, shared, salt)
	if err != nil {
		return ks, fmt.Errorf("extract: %w", err)
	}

	// info 里带上 th，等于把会话密钥绑到本次握手上。info 是 string，而 th 是
	// 二进制，Go 的 string 可以原样承载任意字节。
	info := func(label string) string { return label + string(th) }

	if ks.i2r, err = hkdf.Expand(sha256.New, prk, info("ghostnet/1 i2r"), keySize); err != nil {
		return ks, fmt.Errorf("派生 i2r 密钥: %w", err)
	}
	if ks.r2i, err = hkdf.Expand(sha256.New, prk, info("ghostnet/1 r2i"), keySize); err != nil {
		return ks, fmt.Errorf("派生 r2i 密钥: %w", err)
	}

	npI, err := hkdf.Expand(sha256.New, prk, info("ghostnet/1 i2r nonce"), noncePrefixSize)
	if err != nil {
		return ks, fmt.Errorf("派生 i2r 前缀: %w", err)
	}
	npR, err := hkdf.Expand(sha256.New, prk, info("ghostnet/1 r2i nonce"), noncePrefixSize)
	if err != nil {
		return ks, fmt.Errorf("派生 r2i 前缀: %w", err)
	}
	copy(ks.npI[:], npI)
	copy(ks.npR[:], npR)

	return ks, nil
}

// writeJSON 把一帧编码成单行 JSON 写出。
func writeJSON(conn net.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("编码握手帧: %w", err)
	}
	if len(b)+1 > maxHandshakeFrame {
		return ErrHandshakeTooLarge
	}
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return err
	}
	return nil
}

// readJSON 读取一行并解码。
func readJSON(br *bufio.Reader, dst any) error {
	line, err := readLine(br, maxHandshakeFrame)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(line, dst); err != nil {
		return fmt.Errorf("解析握手帧: %w", err)
	}
	return nil
}

// readLine 读取一行（不含换行符），超过 max 字节即报错。
//
// 不能直接用 br.ReadBytes('\n')：对端可以一直不发换行，让缓冲区无限增长。
func readLine(br *bufio.Reader, max int) ([]byte, error) {
	line := make([]byte, 0, 256)
	for {
		b, err := br.ReadByte()
		if err != nil {
			return nil, err
		}
		if b == '\n' {
			return line, nil
		}
		if len(line) >= max {
			return nil, ErrHandshakeTooLarge
		}
		line = append(line, b)
	}
}
