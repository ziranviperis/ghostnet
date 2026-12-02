package secure

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"math"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/ziranviperis/ghostnet/internal/identity"
)

// newIdentity 生成一个随机身份。
func newIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("生成密钥: %v", err)
	}
	return &identity.Identity{Priv: priv}
}

// connectedPair 返回一条真实 TCP 连接的两端。
//
// 刻意不用 net.Pipe：它是全同步的，Write 会阻塞到对端 Read。两个同角色握手里
// 双方都在写（或都在读），用 net.Pipe 会直接互等挂死，测出来的是超时而不是
// "协议拒绝"——那就什么都没证明。TCP 有内核缓冲区，同角色双方都能把第一帧发完，
// 然后撞在步骤校验上。
func connectedPair(t *testing.T) (client, server net.Conn) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听: %v", err)
	}
	defer ln.Close()

	type accepted struct {
		conn net.Conn
		err  error
	}
	ch := make(chan accepted, 1)
	go func() {
		conn, err := ln.Accept()
		ch <- accepted{conn, err}
	}()

	client, err = net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("拨号: %v", err)
	}
	got := <-ch
	if got.err != nil {
		t.Fatalf("接受连接: %v", got.err)
	}

	t.Cleanup(func() {
		_ = client.Close()
		_ = got.conn.Close()
	})
	return client, got.conn
}

// testSession 是一次已完成握手的会话，连同底层的裸连接。
//
// 裸连接是给负向测试用的：绕过 AEAD 直接往对端写伪造字节，正是恶意对端能做的事。
type testSession struct {
	client, server       *Conn
	clientRaw, serverRaw net.Conn
}

// handshakeConns 跑一次成功的握手。
func handshakeConns(t *testing.T, idA, idB *identity.Identity) testSession {
	t.Helper()
	clientRaw, serverRaw := connectedPair(t)

	type res struct {
		c   *Conn
		err error
	}
	ch := make(chan res, 1)
	go func() {
		c, err := accept(serverRaw, idB, Profile{}, rand.Reader, 3*time.Second)
		ch <- res{c, err}
	}()

	client, err := dial(clientRaw, idA, idB.ID(), Profile{}, rand.Reader, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	got := <-ch
	if got.err != nil {
		t.Fatalf("Accept: %v", got.err)
	}

	return testSession{client: client, server: got.c, clientRaw: clientRaw, serverRaw: serverRaw}
}

func TestHandshakeEstablishesASession(t *testing.T) {
	idA, idB := newIdentity(t), newIdentity(t)
	s := handshakeConns(t, idA, idB)

	if s.client.PeerID() != idB.ID() {
		t.Errorf("发起方看到的对端是 %q，期望 %q", s.client.PeerID(), idB.ID())
	}
	if s.server.PeerID() != idA.ID() {
		t.Errorf("响应方看到的对端是 %q，期望 %q", s.server.PeerID(), idA.ID())
	}

	// 两个方向必须用不同的 nonce 前缀，否则同一对密钥配同一串计数器会撞 nonce。
	if s.client.sendPrefix == s.client.recvPrefix {
		t.Error("同一会话的两个方向共用了 nonce 前缀")
	}
	// 一个方向的发送前缀必须等于对端该方向的接收前缀，否则密钥协商没有对齐。
	if s.client.sendPrefix != s.server.recvPrefix {
		t.Error("发起方→响应方的 nonce 前缀两边不一致")
	}
	if s.client.recvPrefix != s.server.sendPrefix {
		t.Error("响应方→发起方的 nonce 前缀两边不一致")
	}
}

func TestMessagesFlowBothWays(t *testing.T) {
	idA, idB := newIdentity(t), newIdentity(t)
	s := handshakeConns(t, idA, idB)

	if err := s.client.WriteMessage(1, []byte("你好，world")); err != nil {
		t.Fatalf("发起方发送: %v", err)
	}
	typ, body, err := s.server.ReadMessage()
	if err != nil {
		t.Fatalf("响应方接收: %v", err)
	}
	if typ != 1 || string(body) != "你好，world" {
		t.Errorf("收到 (%d, %q)", typ, body)
	}

	if err := s.server.WriteMessage(2, nil); err != nil {
		t.Fatalf("响应方发送: %v", err)
	}
	typ, body, err = s.client.ReadMessage()
	if err != nil {
		t.Fatalf("发起方接收: %v", err)
	}
	if typ != 2 || len(body) != 0 {
		t.Errorf("空正文收到 (%d, %q)", typ, body)
	}

	big := bytes.Repeat([]byte("x"), 4096)
	if err := s.client.WriteMessage(3, big); err != nil {
		t.Fatalf("发送大正文: %v", err)
	}
	if _, got, err := s.server.ReadMessage(); err != nil || !bytes.Equal(got, big) {
		t.Fatalf("大正文没有原样到达: err=%v, len=%d", err, len(got))
	}

	// 连发多条，验证计数器在同一个会话里持续推进。
	for i := 0; i < 5; i++ {
		if err := s.client.WriteMessage(uint8(i), []byte{byte(i)}); err != nil {
			t.Fatalf("第 %d 条发送失败: %v", i, err)
		}
	}
	for i := 0; i < 5; i++ {
		typ, body, err := s.server.ReadMessage()
		if err != nil {
			t.Fatalf("第 %d 条接收失败: %v", i, err)
		}
		if typ != uint8(i) || len(body) != 1 || body[0] != byte(i) {
			t.Fatalf("第 %d 条内容不对: (%d, %q)", i, typ, body)
		}
	}
}

// TestAcceptRejectsResponderFrameAsFirstMessage 验证角色绑定：攻击者直接朝 accept
// 发一帧本来就该由响应方发出的 helloAck，必须在第一步就被拒。
//
// 这才是"两个响应方互相握手"真正想证明的东西。直接写两个 accept 对着握手是测不
// 出来的：两边第一步都在等 hello，一个字节都不会交换，最后只能等到超时——而超时
// 证明不了任何角色绑定，只能证明双方都很守规矩地在等。
func TestAcceptRejectsResponderFrameAsFirstMessage(t *testing.T) {
	idA, idB := newIdentity(t), newIdentity(t)
	clientRaw, serverRaw := connectedPair(t)

	eph, nonce, err := newEphemeral(rand.Reader)
	if err != nil {
		t.Fatalf("生成临时密钥: %v", err)
	}
	ack := helloFrame{
		Step:  stepHelloAck,
		V:     Version,
		ID:    idA.ID(),
		Pub:   idA.PublicKey(),
		Eph:   eph.PublicKey().Bytes(),
		Nonce: nonce,
		Sig:   idA.Sign(make([]byte, 32)),
	}
	go func() {
		if err := writeJSON(clientRaw, ack); err != nil {
			t.Logf("写 helloAck: %v", err)
		}
	}()

	_, err = accept(serverRaw, idB, Profile{}, rand.Reader, 2*time.Second)
	if !errors.Is(err, ErrBadStep) {
		t.Fatalf("期望 %v，实际 %v", ErrBadStep, err)
	}
}

// TestTwoInitiatorsCannotHandshake 是同一件事的另一面：两个发起方都在等 helloAck，
// 收到的却是 hello。
func TestTwoInitiatorsCannotHandshake(t *testing.T) {
	idA, idB := newIdentity(t), newIdentity(t)
	a, b := connectedPair(t)

	errs := make(chan error, 2)
	go func() {
		_, err := dial(a, idA, "", Profile{}, rand.Reader, 2*time.Second)
		errs <- err
	}()
	go func() {
		_, err := dial(b, idB, "", Profile{}, rand.Reader, 2*time.Second)
		errs <- err
	}()

	for i := 1; i <= 2; i++ {
		if err := <-errs; !errors.Is(err, ErrBadStep) {
			t.Fatalf("第 %d 个发起方: 期望 %v，实际 %v", i, ErrBadStep, err)
		}
	}
}

// recordingConn 把从对端读到的字节原样留一份，用来录制一条真实的 helloAck。
type recordingConn struct {
	net.Conn
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *recordingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.mu.Lock()
	c.buf.Write(p[:n])
	c.mu.Unlock()
	return n, err
}

func (c *recordingConn) snapshot() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.buf.Bytes()...)
}

// TestInitiatorRejectsReplayedHelloAck 验证整段握手里最要紧的一条性质：
// 旧会话里的 helloAck 无法重放。
//
// 签名覆盖的 transcript 里既有对方的临时公钥，也有本次的新鲜 nonce。攻击者把
// 录下来的 helloAck 原样回放时，自己的临时公钥与 nonce 都是新的，摘要不同，
// 签名必然对不上。
func TestInitiatorRejectsReplayedHelloAck(t *testing.T) {
	idA, idB := newIdentity(t), newIdentity(t)

	// 先跑一次正常握手，把响应方发出的那一行 helloAck 录下来。
	recordedRaw, serverRaw := connectedPair(t)
	rec := &recordingConn{Conn: recordedRaw}
	go func() {
		if _, err := accept(serverRaw, idB, Profile{}, rand.Reader, 3*time.Second); err != nil {
			t.Logf("录制会话的响应方退出: %v", err)
		}
	}()
	if _, err := dial(rec, idA, idB.ID(), Profile{}, rand.Reader, 3*time.Second); err != nil {
		t.Fatalf("首次握手应当成功: %v", err)
	}
	captured := rec.snapshot()
	// 录到的是响应方写出的全部字节：helloAck 之后还有已加密的 profile 帧。
	// 回放只取第一行，也就是那帧 helloAck。
	nl := bytes.IndexByte(captured, '\n')
	if nl < 0 {
		t.Fatalf("没有录到完整的一行: %q", captured)
	}
	captured = captured[:nl+1]

	// 再把这条 helloAck 原样回放给一个全新的发起方会话。
	clientRaw, fakeRaw := connectedPair(t)
	go func() {
		if _, err := readLine(bufio.NewReader(fakeRaw), maxHandshakeFrame); err != nil {
			return // 发起方放弃连接时读不到 hello，属正常收场
		}
		_, _ = fakeRaw.Write(captured)
	}()

	_, err := dial(clientRaw, idA, idB.ID(), Profile{}, rand.Reader, 3*time.Second)
	if !errors.Is(err, ErrSignature) {
		t.Fatalf("回放旧 helloAck 应当因签名失败被拒，实际: %v", err)
	}
}

// fakeResponder 扮演一个完整的响应方：读 hello，按 mutate 篡改后回一帧 helloAck，
// 握手成功时继续走完 profile 交换。
//
// 它复用了被测代码的 transcript、签名与派生逻辑，因此矩阵里"原样通过"那一轮必须能
// 让发起方把整个会话建起来——那是整个矩阵的锚点。少了它，每一条"应该失败"都可能
// 只是因为夹具本身就不对。
func fakeResponder(t *testing.T, conn net.Conn, idR *identity.Identity, mutate func(*helloFrame)) {
	t.Helper()
	br := bufio.NewReader(conn)

	var hello helloFrame
	if err := readJSON(br, &hello); err != nil {
		t.Logf("假响应方读 hello 失败: %v", err)
		return
	}

	eph, nonce, err := newEphemeral(rand.Reader)
	if err != nil {
		t.Errorf("假响应方生成临时密钥: %v", err)
		return
	}

	th := transcriptOf(Version,
		hello.Pub, idR.PublicKey(),
		hello.Eph, eph.PublicKey().Bytes(),
		hello.Nonce, nonce)

	ack := helloFrame{
		Step:  stepHelloAck,
		V:     Version,
		ID:    idR.ID(),
		Pub:   idR.PublicKey(),
		Eph:   eph.PublicKey().Bytes(),
		Nonce: nonce,
		Sig:   idR.Sign(th),
	}
	if mutate != nil {
		mutate(&ack)
	}
	if err := writeJSON(conn, ack); err != nil {
		t.Logf("假响应方写 helloAck 失败: %v", err)
		return
	}

	// 被篡改过时发起方会直接放弃连接，这里的读失败是预期的。
	var fin finishFrame
	if err := readJSON(br, &fin); err != nil {
		return
	}

	ks, err := agreeKeys(eph, hello.Eph, hello.Nonce, nonce, th)
	if err != nil {
		t.Logf("假响应方派生密钥失败: %v", err)
		return
	}
	c, err := newConn(conn, br, hello.ID, hello.Pub, false, ks)
	if err != nil {
		t.Logf("假响应方建会话失败: %v", err)
		return
	}
	if err := c.exchangeProfile(Profile{}); err != nil {
		t.Logf("假响应方交换档案失败: %v", err)
	}
}

// dialAgainstFake 用假响应方跑一次发起方握手，返回发起方拿到的错误。
func dialAgainstFake(t *testing.T, idA, idR *identity.Identity, expectID string, mutate func(*helloFrame)) error {
	t.Helper()
	clientRaw, serverRaw := connectedPair(t)
	go fakeResponder(t, serverRaw, idR, mutate)
	_, err := dial(clientRaw, idA, expectID, Profile{}, rand.Reader, 3*time.Second)
	return err
}

func TestInitiatorRejectsTamperedHelloAck(t *testing.T) {
	idA, idR := newIdentity(t), newIdentity(t)

	flip := func(b []byte) []byte {
		out := append([]byte(nil), b...)
		out[0] ^= 0xff
		return out
	}

	cases := []struct {
		name    string
		mutate  func(*helloFrame)
		wantErr error // nil 表示这一轮应当握手成功
	}{
		{name: "原样通过", mutate: nil},
		{name: "翻转签名", mutate: func(f *helloFrame) { f.Sig = flip(f.Sig) }, wantErr: ErrSignature},
		{name: "临时公钥被换", mutate: func(f *helloFrame) { f.Eph = flip(f.Eph) }, wantErr: ErrSignature},
		{name: "nonce 被换", mutate: func(f *helloFrame) { f.Nonce = flip(f.Nonce) }, wantErr: ErrSignature},
		{name: "签名被清空", mutate: func(f *helloFrame) { f.Sig = nil }, wantErr: ErrSignature},
		{name: "版本更高", mutate: func(f *helloFrame) { f.V = Version + 1 }, wantErr: ErrVersionMismatch},
		{name: "版本为 0", mutate: func(f *helloFrame) { f.V = 0 }, wantErr: ErrVersionMismatch},
		{name: "步骤写成 hello", mutate: func(f *helloFrame) { f.Step = stepHello }, wantErr: ErrBadStep},
		{name: "公钥短一字节", mutate: func(f *helloFrame) { f.Pub = f.Pub[:len(f.Pub)-1] }, wantErr: ErrMalformedHello},
		{name: "临时公钥短一字节", mutate: func(f *helloFrame) { f.Eph = f.Eph[:len(f.Eph)-1] }, wantErr: ErrMalformedHello},
		{name: "nonce 短一字节", mutate: func(f *helloFrame) { f.Nonce = f.Nonce[:len(f.Nonce)-1] }, wantErr: ErrMalformedHello},
		{
			name:    "换掉公钥但保留 ID",
			mutate:  func(f *helloFrame) { f.Pub = newIdentity(t).PublicKey() },
			wantErr: ErrIdentityMismatch,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := dialAgainstFake(t, idA, idR, idR.ID(), tc.mutate)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("这一轮应当成功，实际: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("错误是 %v，期望 %v", err, tc.wantErr)
			}
		})
	}
}

// TestInitiatorRejectsUnexpectedPeer 验证 expectID：握手本身可以完全合法，
// 但如果对面不是我要找的那个人，必须拒绝。
func TestInitiatorRejectsUnexpectedPeer(t *testing.T) {
	idA := newIdentity(t)
	idWant := newIdentity(t)
	idActual := newIdentity(t)

	clientRaw, serverRaw := connectedPair(t)
	go func() {
		if _, err := accept(serverRaw, idActual, Profile{}, rand.Reader, 3*time.Second); err != nil {
			t.Logf("响应方退出: %v", err)
		}
	}()

	_, err := dial(clientRaw, idA, idWant.ID(), Profile{}, rand.Reader, 3*time.Second)
	if !errors.Is(err, ErrUnexpectedPeer) {
		t.Fatalf("期望 %v，实际 %v", ErrUnexpectedPeer, err)
	}
}

// TestAcceptRejectsGarbage 验证第一个帧不是 JSON 时干净地失败。
func TestAcceptRejectsGarbage(t *testing.T) {
	idA := newIdentity(t)
	a, b := connectedPair(t)

	go func() {
		_, _ = b.Write([]byte("not json\n"))
	}()

	if _, err := accept(a, idA, Profile{}, rand.Reader, 2*time.Second); err == nil {
		t.Fatal("收到非 JSON 首帧时应当失败")
	}
}

// tamperConn 在需要时改写一次写出的字节，用来制造被篡改的密文。
type tamperConn struct {
	net.Conn
	flipNext bool
}

func (c *tamperConn) Write(p []byte) (int, error) {
	if !c.flipNext {
		return c.Conn.Write(p)
	}
	c.flipNext = false
	q := append([]byte(nil), p...)
	q[len(q)-1] ^= 0xff // 翻在认证标签上
	return c.Conn.Write(q)
}

// TestReadMessageRejectsTamperedCiphertext 验证线上改一个字节就解不开。
func TestReadMessageRejectsTamperedCiphertext(t *testing.T) {
	idA, idB := newIdentity(t), newIdentity(t)
	clientRaw, serverRaw := connectedPair(t)
	tc := &tamperConn{Conn: clientRaw}

	type res struct {
		c   *Conn
		err error
	}
	ch := make(chan res, 1)
	go func() {
		c, err := accept(serverRaw, idB, Profile{}, rand.Reader, 3*time.Second)
		ch <- res{c, err}
	}()

	client, err := dial(tc, idA, idB.ID(), Profile{}, rand.Reader, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	got := <-ch
	if got.err != nil {
		t.Fatalf("Accept: %v", got.err)
	}

	tc.flipNext = true
	if err := client.WriteMessage(1, []byte("hi")); err != nil {
		t.Fatalf("发送: %v", err)
	}

	if _, _, err := got.c.ReadMessage(); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("被篡改的帧应当认证失败，实际: %v", err)
	}
}

// TestReadMessageRejectsOversizedLength 验证恶意的长度字段在分配内存之前被拒。
func TestReadMessageRejectsOversizedLength(t *testing.T) {
	idA, idB := newIdentity(t), newIdentity(t)
	s := handshakeConns(t, idA, idB)

	var header [4]byte
	binary.BigEndian.PutUint32(header[:], math.MaxUint32)
	if _, err := s.serverRaw.Write(header[:]); err != nil {
		t.Fatalf("写长度头: %v", err)
	}

	if _, _, err := s.client.ReadMessage(); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("期望 %v，实际 %v", ErrFrameTooLarge, err)
	}
}

// TestCounterExhaustion 验证计数器到顶时报错而不是回绕。
//
// 回绕会让同一对密钥重复使用同一个 nonce，而 GCM 的 nonce 一旦复用，密文就可以
// 被伪造——这必须是一个显式的错误，而不是悄悄发生的事故。
func TestCounterExhaustion(t *testing.T) {
	idA, idB := newIdentity(t), newIdentity(t)
	s := handshakeConns(t, idA, idB)

	s.client.sendCounter = math.MaxUint64
	if err := s.client.WriteMessage(1, []byte("x")); !errors.Is(err, ErrCounterExhausted) {
		t.Fatalf("发送侧期望 %v，实际 %v", ErrCounterExhausted, err)
	}

	s.client.recvCounter = math.MaxUint64
	if _, _, err := s.client.ReadMessage(); !errors.Is(err, ErrCounterExhausted) {
		t.Fatalf("接收侧期望 %v，实际 %v", ErrCounterExhausted, err)
	}
}

// TestHandshakeTimesOut 验证对端连上就不说话时，握手会被自己的时限收掉，
// 而不是永久占住 goroutine。
func TestHandshakeTimesOut(t *testing.T) {
	idA := newIdentity(t)
	a, _ := connectedPair(t)

	start := time.Now()
	_, err := accept(a, idA, Profile{}, rand.Reader, 150*time.Millisecond)
	if err == nil {
		t.Fatal("无人应答时握手应当超时失败")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("超时用了 %v，明显超过设定的 150ms", elapsed)
	}
}

// TestProfileIsExchanged 验证双方在握手之后互发档案，内容原样到达，且各自拿到的是
// 对方的而不是自己的。
func TestProfileIsExchanged(t *testing.T) {
	idA, idB := newIdentity(t), newIdentity(t)
	clientRaw, serverRaw := connectedPair(t)

	clientProfile := Profile{
		Name:      "alpha",
		Endpoints: []ProfileEndpoint{{Network: "tcp", Addr: "172.16.181.165:9201"}},
	}
	serverProfile := Profile{Name: "beta"}

	type res struct {
		c   *Conn
		err error
	}
	ch := make(chan res, 1)
	go func() {
		c, err := accept(serverRaw, idB, serverProfile, rand.Reader, 3*time.Second)
		ch <- res{c, err}
	}()

	client, err := dial(clientRaw, idA, idB.ID(), clientProfile, rand.Reader, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	got := <-ch
	if got.err != nil {
		t.Fatalf("Accept: %v", got.err)
	}

	// 发起方看到的应当是响应方的档案。
	seen := client.PeerProfile()
	if seen.Name != "beta" {
		t.Errorf("发起方看到的名字是 %q，期望 beta", seen.Name)
	}
	if len(seen.Endpoints) != 0 {
		t.Errorf("响应方没有自报地址，却收到 %+v", seen.Endpoints)
	}

	// 响应方看到的应当是发起方的档案。
	seenByServer := got.c.PeerProfile()
	if seenByServer.Name != "alpha" {
		t.Errorf("响应方看到的名字是 %q，期望 alpha", seenByServer.Name)
	}
	if len(seenByServer.Endpoints) != 1 || seenByServer.Endpoints[0].Addr != "172.16.181.165:9201" {
		t.Errorf("响应方看到的地址不对：%+v", seenByServer.Endpoints)
	}
}

// TestPeerProfileIsACopy 验证取档案拿到的是一份副本，改它不会影响会话内部状态。
func TestPeerProfileIsACopy(t *testing.T) {
	idA, idB := newIdentity(t), newIdentity(t)
	clientRaw, serverRaw := connectedPair(t)

	serverProfile := Profile{
		Name:      "beta",
		Endpoints: []ProfileEndpoint{{Network: "tcp", Addr: "1.2.3.4:9000"}},
	}
	go func() {
		if _, err := accept(serverRaw, idB, serverProfile, rand.Reader, 3*time.Second); err != nil {
			t.Logf("Accept: %v", err)
		}
	}()

	client, err := dial(clientRaw, idA, idB.ID(), Profile{}, rand.Reader, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	first := client.PeerProfile()
	first.Endpoints[0].Addr = "tampered"
	first.Name = "tampered"

	second := client.PeerProfile()
	if second.Name == "tampered" || second.Endpoints[0].Addr == "tampered" {
		t.Errorf("档案被外部改动影响了：%+v", second)
	}
}

// TestProfileExchangeRejectsBusinessFrame 验证对方在第一帧发业务消息（而不是档案）时
// 会被拒。
//
// 这是会话层与业务层的帧类型边界：0 号由会话层保留，业务类型从 1 开始。搞错的后果
// 是会把一条聊天帧当档案解析，或者反过来。
func TestProfileExchangeRejectsBusinessFrame(t *testing.T) {
	idA, idB := newIdentity(t), newIdentity(t)
	s := handshakeConns(t, idA, idB)

	done := make(chan error, 1)
	go func() { done <- s.client.exchangeProfile(Profile{}) }()

	// 服务端在会话已建立之后发一条业务帧，客户端却还在等档案。
	if err := s.server.WriteMessage(uint8(1), []byte("not-a-profile")); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}

	if err := <-done; !errors.Is(err, ErrBadStep) {
		t.Fatalf("期望 %v，实际 %v", ErrBadStep, err)
	}
}
