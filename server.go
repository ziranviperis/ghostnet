package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/protocol"
	"github.com/ziranviperis/ghostnet/internal/secure"
	"github.com/ziranviperis/ghostnet/internal/transport"
)

// msgHandler 在收到一条入站消息时被调用。
//
// m.From 由本文件在认证之后填入会话证实的 PeerID，不是线路上送来的值——这是
// 加密之后"再没有可以伪造的字段"的落点。
type msgHandler func(r peer.Reach, m protocol.Message)

// defaultIdleTimeout 是一条已认证连接允许的最长静默时间。
//
// 本协议里一条消息就是一次投递，任何超过这个时间还没发出完整消息的连接，要么
// 对端卡死，要么是有人在占着连接不放。没有这个上限，几百条空连接就能让服务端
// 常驻几百个 goroutine 和文件描述符——实测中一条挂起的连接会一直活到进程结束。
const defaultIdleTimeout = 60 * time.Second

// server 是入站连接的管理者：并发接受外部连接，每条连接一个 goroutine。
//
// 并发是必须的：发现层可以同时看到多个节点，串行处理会让第二个对端一直排队，
// 而且一个阻塞不发的对端会把整台机器拖死。
type server struct {
	ln          transport.Listener
	me          *identity.Identity
	local       secure.Profile
	onMsg       msgHandler
	idleTimeout time.Duration
	serveDone   chan struct{}

	mu    sync.Mutex
	conns map[net.Conn]struct{}
	wg    sync.WaitGroup
}

// newServer 用已建好的监听器与本地身份构造 server。onMsg 可以为 nil。
func newServer(ln transport.Listener, me *identity.Identity, local secure.Profile, onMsg msgHandler) *server {
	return &server{
		ln:          ln,
		me:          me,
		local:       local,
		onMsg:       onMsg,
		idleTimeout: defaultIdleTimeout,
		serveDone:   make(chan struct{}),
		conns:       make(map[net.Conn]struct{}),
	}
}

// serve 接受连接直到 listener 被关闭，正常关闭时返回 nil。
//
// 返回前会 close(serveDone)：shutdown 靠它确认"不会再有新连接被登记"，
// 从而避免 WaitGroup 的 Add 与 Wait 并发——那是 sync.WaitGroup 文档明确禁止的用法。
func (s *server) serve() error {
	defer close(s.serveDone)

	for {
		conn, err := s.ln.Accept()
		if err != nil {
			// 关闭 listener 会让 Accept 返回 net.ErrClosed，属于正常收尾。
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return fmt.Errorf("accept: %w", err)
		}

		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()

		s.wg.Add(1)
		go func(conn net.Conn) {
			defer s.wg.Done()
			s.handle(conn)
		}(conn)
	}
}

// handle 先完成握手，再在认证后的会话上循环读取消息。
//
// 连接由本函数负责关闭，并在关闭后从登记表中注销；shutdown 靠这张表把阻塞在
// 读上的连接踢醒。
func (s *server) handle(conn net.Conn) {
	defer func() {
		_ = conn.Close()
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
	}()

	// 握手自己带时限（secure.HandshakeTimeout），失败在这里是常态：端口扫描、
	// 旧版本节点、组播里的误连都会走到这一步。所以只记 Debug，不刷 Info。
	sc, err := secure.Accept(conn, s.me, s.local)
	if err != nil {
		slog.Debug("handshake failed", "addr", conn.RemoteAddr(), "err", err)
		return
	}
	// 入站方向只看得到 socket 层的对端源地址（临时端口），所以实际地址与对端自报的
	// 监听地址必须分开带出去，由界面决定怎么呈现。
	reach := peer.Reach{
		Actual:   endpointFromAddr(conn.RemoteAddr()),
		Declared: endpointsFromProfile(sc.PeerProfile()),
	}
	slog.Info("peer authenticated", "addr", conn.RemoteAddr(), "peer", sc.PeerID())

	for {
		// 每次读之前重置超时。限制的是"静默"而不是"连接总时长"：
		// 一个持续发消息的长连接不会被误杀，而一条挂着不说话的连接会被踢掉。
		//
		// 必须设在握手之后：握手成功时会清掉自己设的 deadline。
		if err := conn.SetReadDeadline(time.Now().Add(s.idleTimeout)); err != nil {
			slog.Warn("set read deadline failed", "addr", conn.RemoteAddr(), "err", err)
			return
		}

		typ, body, err := sc.ReadMessage()
		if err != nil {
			switch {
			case errors.Is(err, io.EOF):
				slog.Info("peer disconnected", "addr", conn.RemoteAddr(), "peer", sc.PeerID())
			case errors.Is(err, net.ErrClosed):
				// shutdown 主动关掉的连接，不是故障。
			case isTimeout(err):
				slog.Info("peer idle timeout", "addr", conn.RemoteAddr(), "peer", sc.PeerID(), "idle", s.idleTimeout)
			case errors.Is(err, secure.ErrAuthFailed):
				// 会话已建立却解不开，只可能是对端有 bug 或有人在中途改动字节。
				slog.Warn("message authentication failed", "addr", conn.RemoteAddr(), "peer", sc.PeerID())
			default:
				slog.Warn("read failed", "addr", conn.RemoteAddr(), "peer", sc.PeerID(), "err", err)
			}
			return
		}

		if s.onMsg != nil {
			s.onMsg(reach, protocol.Message{
				Type: protocol.Type(typ),
				// 身份取自会话，不取自报文。报文里根本没有这个字段。
				From: sc.PeerID(),
				Body: string(body),
			})
		}
	}
}

// isTimeout 判断错误是否为超时。读超时和真正的读失败要分开处理：前者是策略生效，
// 后者才是故障。
func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// shutdown 停止接受新连接、关闭所有已建立的连接，并等待处理 goroutine 退出。
//
// 顺序关键：先关 listener 让 Accept 返回，再等 serve 退出（此后不会再有连接被登记），
// 然后关掉每条连接把阻塞在读上的 handle 踢醒，最后等全部 goroutine 结束。
// 反过来做会死锁——wg.Wait 会永远等那些还卡在 ReadMessage 上的 goroutine。
func (s *server) shutdown() {
	_ = s.ln.Close()
	<-s.serveDone

	s.mu.Lock()
	for conn := range s.conns {
		_ = conn.Close()
	}
	s.mu.Unlock()

	s.wg.Wait()
}
