package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/transport"
)

func ep(addr string) transport.Endpoint {
	return transport.Endpoint{Network: transport.NetworkTCP, Addr: addr}
}

// TestChatShowsSessionAddressInbound 验证入站消息把两种地址都显示出来。
//
// 这是 M2 验收标准里的一条：实际接入的 socket 地址 与 对端自报的监听地址，两项
// 都要看得见，而且不能混成一句。
func TestChatShowsSessionAddressInbound(t *testing.T) {
	m := testModel(140, 30, samplePeer(idA, "alpha"))
	m.appendChat(idA, chatEntry{
		at:     time.Now(),
		fromID: idA,
		body:   "hi",
		reach: peer.Reach{
			Actual:   ep("172.16.181.165:60218"),
			Declared: []transport.Endpoint{ep("172.16.181.165:9101")},
		},
	})

	view := m.View()
	for _, want := range []string{"172.16.181.165:60218", "声明", "172.16.181.165:9101"} {
		if !strings.Contains(view, want) {
			t.Errorf("界面里应当出现 %q", want)
		}
	}
}

// TestSentStatusShowsAddress 验证发送成功时状态栏报出实际使用的地址。
//
// 多地址场景里用户提交一次发送、拨号可能退到后面几个候选，状态栏是他唯一能知道
// "这次到底走了哪个地址"的地方。
func TestSentStatusShowsAddress(t *testing.T) {
	m := testModel(100, 30, samplePeer(idA, "alpha"))
	m.deps.Send = func(peer.Peer, string) (peer.Reach, peer.Failure, error) {
		return peer.Reach{Actual: ep("10.0.0.1:9000")}, peer.FailureNone, nil
	}

	m.input.SetValue("hi")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)

	next, _ := m.Update(cmd())
	m = next.(Model)

	if !strings.Contains(m.status, "10.0.0.1:9000") {
		t.Errorf("状态栏是 %q，应当带上实际使用的地址", m.status)
	}
}

// TestChatWithoutAddressStaysClean 验证没有地址时不渲染多余的分隔符。
func TestChatWithoutAddressStaysClean(t *testing.T) {
	m := testModel(120, 30, samplePeer(idA, "alpha"))
	m.appendChat(idA, chatEntry{at: time.Now(), fromID: idA, body: "hi"})

	for _, line := range strings.Split(m.View(), "\n") {
		if strings.Contains(line, "hi") && strings.Contains(line, "<-") {
			t.Errorf("没有地址时不该出现箭头：%q", line)
		}
	}
}
