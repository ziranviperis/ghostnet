package main

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/protocol"
	"github.com/ziranviperis/ghostnet/internal/secure"
	"github.com/ziranviperis/ghostnet/internal/transport"
)

const (
	// dialTimeout 是一次投递在拨号上允许花掉的总时间，也是单地址时的上限。
	// 局域网里对端应该秒回，3 秒不通就是真不通。
	dialTimeout = 3 * time.Second

	// minAttemptTimeout 是多地址摊分之后单次尝试的下限。局域网里一秒已极宽裕。
	minAttemptTimeout = 1 * time.Second

	// writeTimeout 是握手完成后写一条消息的时限。
	writeTimeout = 3 * time.Second

	// failureCooldown 是一个地址失败之后被跳过的时长。
	//
	// 取固定窗口而不是指数退避：这里的重试由用户发消息驱动，没有后台循环，指数
	// 退避攒不出收益，只会让"对端刚恢复"这件事更晚被发现。窗口比 dialTimeout 略长，
	// 才能真正省下一次尝试。
	failureCooldown = 5 * time.Second
)

// endpointState 是本进程对某个地址的尝试经验。它不是关于世界的事实，所以不写回
// peer.Store，也就不会被落盘。
type endpointState struct {
	lastAttempt time.Time // 最近一次尝试（成功或失败）
	failedAt    time.Time // 最近一次失败
	lastOK      time.Time // 最近一次成功
}

// sender 是投递一条聊天消息的唯一实现：选地址、拨号、握手、加密、写帧。
//
// 两个前端（行式 REPL 与全屏界面）都通过注入的函数值调用它，UI 包因此既不接触
// net.Dial，也不接触 internal/secure。
//
// 它带有跨消息的状态（每个地址的失败记录），因此必须用 newSender 构造并共享同一个
// 实例——每条消息现造一个的话，失败冷却就永远不会生效。
type sender struct {
	me    *identity.Identity
	local secure.Profile

	mu    sync.Mutex
	state map[string]endpointState
}

// newSender 构造一个可在多个 goroutine 间共享的投递器。
func newSender(me *identity.Identity, local secure.Profile) *sender {
	return &sender{me: me, local: local, state: make(map[string]endpointState)}
}

// Send 把 body 投递给 to，按候选顺序逐个尝试，发完即关。
//
// 每条消息单独建连：MVP 阶段不维护连接池，也就不需要处理重连、心跳、对端掉线。
// 代价是每条消息多一次 1.5 RTT 的握手，局域网里可以忽略。
//
// 身份由握手证明，而不是由报文自称：to.ID 来自发现层那条自洽的记录，握手会验证
// 对端确实持有对应私钥；对不上就整条投递失败。
func (s *sender) Send(to peer.Peer, body string) (peer.Reach, error) {
	all := to.Candidates()
	if len(all) == 0 {
		return peer.Reach{}, errors.New("这个节点没有可用地址")
	}

	ready, _ := s.plan(all, time.Now())
	if len(ready) == 0 {
		return peer.Reach{}, fmt.Errorf("这个节点的 %d 个地址都刚刚失败过，稍后再试", len(all))
	}

	// 预算按候选数摊分：三个地址各等 3 秒就是 9 秒，用户看到的是"转圈然后失败"。
	timeout := attemptTimeout(len(ready))

	var firstErr error
	for _, ep := range ready {
		reach, err := s.deliver(ep, to.ID, body, timeout)
		if err == nil {
			s.recordSuccess(ep.Key())
			return reach, nil
		}
		s.recordFailure(ep.Key())
		if firstErr == nil {
			// 保留第一个候选的错误：它是首选地址，对用户最有解释力。
			firstErr = err
		}
	}
	return peer.Reach{}, firstErr
}

// plan 决定这一轮试哪些地址，以及按什么顺序试。
//
// 两条规则：
//
//   - 最近 failureCooldown 内失败过的地址直接跳过，不再白等一次超时；
//   - 最近成功过的地址提到最前面（粘性），其余保持 Candidates 给出的顺序。
func (s *sender) plan(candidates []peer.Endpoint, now time.Time) (ready, backedOff []peer.Endpoint) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, ep := range candidates {
		if st, ok := s.state[ep.Key()]; ok && !st.failedAt.IsZero() && now.Sub(st.failedAt) < failureCooldown {
			backedOff = append(backedOff, ep)
			continue
		}
		ready = append(ready, ep)
	}

	slices.SortStableFunc(ready, func(a, b peer.Endpoint) int {
		ao, bo := s.succeeded(a.Key()), s.succeeded(b.Key())
		switch {
		case ao && !bo:
			return -1
		case !ao && bo:
			return 1
		default:
			return 0
		}
	})
	return ready, backedOff
}

// succeeded 判断某个地址最近一次尝试是不是成功的。
//
// 只看"最后一次成功晚于最后一次失败"：一个曾经能用、现在一直失败的地址不应该继续
// 霸占首选位置。
func (s *sender) succeeded(key string) bool {
	st, ok := s.state[key]
	if !ok {
		return false
	}
	return !st.lastOK.IsZero() && st.lastOK.After(st.failedAt)
}

// recordFailure 记下一次失败，让这个地址在冷却窗口内被跳过。
func (s *sender) recordFailure(key string) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()

	st := s.state[key]
	st.lastAttempt = now
	st.failedAt = now
	s.state[key] = st
}

// recordSuccess 记下一次成功，并清掉失败标记。
func (s *sender) recordSuccess(key string) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()

	st := s.state[key]
	st.lastAttempt = now
	st.lastOK = now
	st.failedAt = time.Time{}
	s.state[key] = st
}

// deliver 在一个地址上完成一次投递。
//
// timeout 只约束 TCP 连接；握手阶段用的是 secure 自己的时限。所以在"连得上但
// 不说话"这种病态情况下，单次尝试的上界是两者之和，而不是 timeout。
func (s *sender) deliver(ep peer.Endpoint, expectID, body string, timeout time.Duration) (peer.Reach, error) {
	conn, err := transport.Dial(ep.Endpoint, timeout)
	if err != nil {
		return peer.Reach{}, fmt.Errorf("连不上 %s（%v）", ep, err)
	}
	defer conn.Close()

	// expectID 为空时表示接受对端身份（手动连接的情形）；非空则要求完全匹配。
	sc, err := secure.Dial(conn, s.me, expectID, s.local)
	if err != nil {
		return peer.Reach{}, fmt.Errorf("与 %s 认证失败（%v）", ep, err)
	}
	defer sc.Close()

	// 握手结束时清掉了它自己的 deadline，写这条消息得自己再设一个。
	if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return peer.Reach{}, fmt.Errorf("设置写超时: %w", err)
	}

	if err := sc.WriteMessage(uint8(protocol.TypeChat), []byte(body)); err != nil {
		return peer.Reach{}, err
	}

	// 出站方向的实际地址就是这条候选：多地址时会退到后面几个，界面得知道真正用的是哪个。
	return peer.Reach{
		Actual:   ep.Endpoint,
		Declared: endpointsFromProfile(sc.PeerProfile()),
	}, nil
}

// attemptTimeout 把拨号预算摊到 n 个候选上。
//
// 多地址不能让等待时间成倍增长：总时长仍然受 dialTimeout 约束，单次不低于
// minAttemptTimeout。
func attemptTimeout(n int) time.Duration {
	if n <= 1 {
		return dialTimeout
	}
	t := dialTimeout / time.Duration(n)
	if t < minAttemptTimeout {
		return minAttemptTimeout
	}
	return t
}
