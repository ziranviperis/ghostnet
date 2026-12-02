// Package tui 提供全屏交互界面。
//
// 它与外部世界只有一个方向的耦合：网络事件先进一个有缓冲的 channel，界面再用
// tea.Cmd 逐个取出来。刻意不用 tea.Program.Send——那个调用在程序退出后会永久
// 阻塞，而调用方是网络 goroutine，不值得为了少几行代码给它埋这个雷。
//
// 节点表则直接读 peer.Store 的快照：Store 本身并发安全，快照是值拷贝，不共享
// 任何可变状态。
package tui

import (
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
)

// IncomingMsg 是一条收到的消息。展示用的名字由界面自己从节点表反查，网络层
// 只负责把 PeerID、正文和这次会话的地址送进来。
type IncomingMsg struct {
	FromID string
	Body   string
	Reach  peer.Reach
}

// HistoryEntry 是一条从磁盘读回的旧消息。
//
// 它不带地址：落盘的字段只有时间、方向、正文——一条几周前的消息当时走了哪个地址，
// 记下来也没有意义，反而会让人以为那是当前状态。
type HistoryEntry struct {
	At   time.Time
	Self bool
	Body string
}

// sentMsg 是一次发送的结果，由 tea.Cmd 在后台完成后回投。
type sentMsg struct {
	toID  string
	body  string
	at    time.Time
	reach peer.Reach
	err   error
}

// connectedMsg 是一次手动连接的结果，由 tea.Cmd 在后台完成后回投。
type connectedMsg struct {
	addr string
	p    peer.Peer
	err  error
}

// tickMsg 驱动节点表刷新与相对时间重绘。
type tickMsg time.Time

// chatEntry 是一条会话记录。
//
// at 是本地收到的时刻，不是发送方的时刻：协议里没有时间字段，与其伪造一个
// 可能因时钟不同步而错乱的发送时间，不如老实记录"我是什么时候收到的"。
type chatEntry struct {
	at      time.Time
	fromID  string // 对端 PeerID；自己发的为空
	self    bool
	body    string
	failure bool       // 这一行是发送失败的提示，不是真正的消息
	reach   peer.Reach // 这条消息实际走的是哪个地址
}

// node 是左栏的一行：节点本身 + 它此刻在线与否 + 未读条数。
type node struct {
	peer   peer.Peer
	online bool
	unread int
}

// statusKind 决定状态栏文字的颜色。
type statusKind int

const (
	statusInfo statusKind = iota
	statusOK
	statusErr
)

const (
	// maxChatEntries 是每个会话保留的最大条数。
	maxChatEntries = 300
	// maxOfflineShown 是最多展示多少个已离线节点。离线项只是"最近见过"的
	// 记忆，留太多既没用又挤占列表。
	maxOfflineShown = 20
	// maxKnown 是"见过"总表的硬上限，防止长期运行后无限增长。
	maxKnown = 200
)

// Deps 是界面的外部依赖。
type Deps struct {
	SelfID   string
	SelfName string
	Port     uint16
	Store    *peer.Store        // 只读，周期性取快照
	Inbox    <-chan IncomingMsg // 网络层投递入站消息
	Quit     func()             // 请求整个进程停止

	// OnlineTimeout 是一个节点静默多久之后算离线。
	//
	// 判据必须看「最近有没有广播」，不能看「在不在节点表里」：手动添加的地址永不
	// 于过期，按表判断会让这类节点永远显示在线。
	OnlineTimeout time.Duration

	// Send 把一条消息投递给目标节点。拨号、超时、加密握手都在这个函数里，界面只
	// 负责把返回的错误变成一行提示——它不碰 net.Dial，也不碰 internal/secure。
	// 调用发生在 tea.Cmd 的 goroutine 里，因此允许阻塞。
	Send func(to peer.Peer, body string) (peer.Reach, error)

	// History 返回某个对端的旧消息，界面启动后据此把会话补回来。
	// nil 表示不读历史（--no-history），此时界面行为与不落盘时完全一致。
	History func(peerID string) []HistoryEntry

	// Connect 做一次手动连接：拨地址、握手、把对端登记进节点表，返回登记后的节点。
	// 同样在 tea.Cmd 里执行，界面不会被一次连接超时卡住。
	Connect func(addr string) (peer.Peer, error)
}

// focus 表示当前按键落在哪个区域。
type focus int

const (
	focusInput focus = iota
	focusList
)

// Model 是界面的全部状态。它只被 Update 改动。
type Model struct {
	deps  Deps
	input textinput.Model

	nodes []node
	sel   int
	known map[string]peer.Peer // 见过的节点，用于把掉线的人留在列表里

	chat   map[string][]chatEntry
	unread map[string]int

	// loaded 记录哪些对端的磁盘历史已经灌过了。refresh 每秒跑一次，没有这个
	// 标记就会每秒都去读一遍盘。
	loaded map[string]bool

	// chatTop 是会话区顶端锚定的条目下标，-1 表示贴在最新消息上。
	// 用"锚定下标"而不是"从底部偏移 N 行"：新消息到达时下标不变，正在翻
	// 历史的用户不会被强行拽回底部。
	chatTop int

	focus focus

	width, height int
	status        string
	statusKind    statusKind
}

// New 构造初始界面。
//
// 初始焦点放在输入框：绝大多数时候用户是在跟当前选中的节点说话，而节点会在
// 第一轮 tick 之后自动选中第一个。
//
// 未设置 Deps.Send / Deps.Connect 时兜底为返回错误的实现，见函数内注释。
func New(d Deps) Model {
	// 这两个函数都是在 tea.Cmd 的 goroutine 里被调用的，漏设时就是一次 nil 调用：
	// panic 发生在后台 goroutine，整个进程随之中止，堆栈里也看不出是哪个依赖
	// 没配。兜底成返回错误的实现，让"缺配置"表现为状态栏上的一行提示，而不是
	// 一次事后难以定位的崩溃。
	if d.Send == nil {
		d.Send = func(peer.Peer, string) (peer.Reach, error) {
			return peer.Reach{}, errors.New("发送功能未初始化")
		}
	}
	if d.Connect == nil {
		d.Connect = func(string) (peer.Peer, error) { return peer.Peer{}, errors.New("手动连接未初始化") }
	}
	// 零值会让所有节点都判定为离线，那不是一个有意义的状态，给一个保守默认。
	if d.OnlineTimeout <= 0 {
		d.OnlineTimeout = 10 * time.Second
	}

	ti := textinput.New()
	ti.Placeholder = "输入消息…"
	ti.CharLimit = 1024
	ti.Prompt = ""
	// 先给一个保守宽度；第一帧 WindowSizeMsg 到达后会按终端宽度重设。
	ti.Width = 40
	// 必须显式聚焦。textinput.Model.Update 的第一行就是"没有焦点就直接返回"，
	// 不给焦点的话启动后敲什么都不会进到输入框里——而界面自己的 focus 字段是
	// focusInput，看起来一切正常，只有真的敲字才会发现没反应。
	// 返回值是光标闪烁的命令，已经在 Init 里批量启动了，这里不用管。
	_ = ti.Focus()

	return Model{
		deps:    d,
		input:   ti,
		known:   make(map[string]peer.Peer),
		chat:    make(map[string][]chatEntry),
		unread:  make(map[string]int),
		loaded:  make(map[string]bool),
		chatTop: -1,
		focus:   focusInput,
		// 初始不写状态文字：左栏的"正在发现…"和会话区空态已经把这件事说清楚了。
		// 状态栏留给操作反馈，免得一条永远不会自己消失的提示长驻在那里。
		status: "",
	}
}

// Init 启动光标闪烁、第一轮 tick 和入站消息泵。
func (m Model) Init() tea.Cmd {
	return tea.Batch(textinput.Blink, m.tick(), waitIncoming(m.deps.Inbox))
}

// tick 安排下一轮刷新。
func (m Model) tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// waitIncoming 从 inbox 取一条消息交给 Update，取完由 Update 再调一次。
//
// 这是把外部 channel 接进 bubbletea 的标准做法：不阻塞事件循环，也不需要
// Program.Send。
func waitIncoming(in <-chan IncomingMsg) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-in
		if !ok {
			return nil
		}
		return msg
	}
}

// Update 处理一条消息并返回新状态。
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		// 输入框必须限宽：超过终端宽度它会折行，把底下的状态栏顶出屏幕。
		w := m.width - 4
		if w < 10 {
			w = 10
		}
		m.input.Width = w
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)

	case tickMsg:
		m.refresh()
		return m, m.tick()

	case IncomingMsg:
		// 不在看这个人时累计未读；正在看就直接读，不需要提醒。
		if cur, ok := m.selected(); !ok || cur.peer.ID != msg.FromID {
			m.unread[msg.FromID]++
		}
		m.appendChat(msg.FromID, chatEntry{at: time.Now(), fromID: msg.FromID, body: msg.Body, reach: msg.Reach})
		m.refresh()
		return m, waitIncoming(m.deps.Inbox)

	case sentMsg:
		if msg.err != nil {
			m.appendChat(msg.toID, chatEntry{at: msg.at, body: "发送失败：" + msg.err.Error(), failure: true})
			m.setStatus("发送失败："+msg.err.Error(), statusErr)
		} else {
			m.appendChat(msg.toID, chatEntry{at: msg.at, self: true, body: msg.body, reach: msg.reach})
			status := "已发送"
			if addr := msg.reach.Actual.Addr; addr != "" {
				status += " · " + addr
			}
			m.setStatus(status, statusOK)
		}
		return m, nil

	case connectedMsg:
		if msg.err != nil {
			m.setStatus("连接失败："+msg.err.Error(), statusErr)
			return m, nil
		}
		m.refresh()
		m.selectByID(msg.p.ID)
		m.setStatus("已连接 "+nodeName(node{peer: msg.p}), statusOK)
		return m, nil
	}

	return m, nil
}

// handleKey 处理按键。焦点决定按键归属，避免"打字时方向键乱跳列表"。
func (m Model) handleKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "ctrl+c":
		m.deps.Quit()
		return m, tea.Quit
	case "pgup":
		// 会话翻页放在最外层：写消息时也可能想回看上文，而 textinput 不占用
		// 这两个键，不会冲突。
		m.scrollChat(-1)
		return m, nil
	case "pgdown":
		m.scrollChat(+1)
		return m, nil
	case "tab":
		if m.focus == focusInput {
			m.focus = focusList
			m.input.Blur()
			return m, nil
		}
		m.focus = focusInput
		return m, m.input.Focus()
	case "esc":
		if m.focus == focusList {
			m.focus = focusInput
			return m, m.input.Focus()
		}
	}

	if m.focus == focusInput {
		if k.String() == "enter" {
			return m.send()
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(k)
		return m, cmd
	}

	// 焦点在节点列表上。
	switch k.String() {
	case "enter":
		m.focus = focusInput
		return m, m.input.Focus()
	case "up", "k":
		m.moveSelection(-1)
	case "down", "j":
		m.moveSelection(+1)
	}
	return m, nil
}

// moveSelection 在节点列表里移动一格，并让窗口跟随。
func (m *Model) moveSelection(delta int) {
	if len(m.nodes) == 0 {
		return
	}
	next := m.sel + delta
	if next < 0 {
		next = 0
	}
	if next >= len(m.nodes) {
		next = len(m.nodes) - 1
	}
	if next == m.sel {
		return
	}
	m.sel = next
	m.chatTop = -1 // 换个人就从最新消息看起
	m.unread[m.nodes[next].peer.ID] = 0
	// 同步未读计数到列表项上，避免要等下一轮 tick 才刷新。
	for i := range m.nodes {
		if m.nodes[i].peer.ID == m.nodes[next].peer.ID {
			m.nodes[i].unread = 0
		}
	}
}

// scrollChat 调整会话区的锚点。delta 为负表示往前翻。
//
// 向上翻时把锚点从 -1 固定成具体下标；翻回底部时重新变回 -1，恢复"跟随最新"。
func (m *Model) scrollChat(delta int) {
	cur, ok := m.selected()
	if !ok {
		return
	}
	entries := m.chat[cur.peer.ID]
	if len(entries) == 0 {
		return
	}

	if m.chatTop < 0 {
		// 当前贴在底部：往上翻从倒数第二条开始（最后一条正在看）。
		m.chatTop = len(entries) - 1
	}

	m.chatTop += delta
	if m.chatTop >= len(entries)-1 {
		m.chatTop = -1 // 回到最新
		return
	}
	if m.chatTop < 0 {
		m.chatTop = 0
	}
}

// send 把输入框里的文本发给当前选中的节点。
//
// 真正的拨号在注入的 Deps.Send 里进行，否则一次 3 秒的连接超时会让整个界面
// 卡住 3 秒。
func (m Model) send() (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(m.input.Value())
	if text == "" {
		return m, nil
	}

	// 以 / 开头的输入是命令，不是消息。
	if strings.HasPrefix(text, "/") {
		return m.runCommand(text)
	}

	cur, ok := m.selected()
	if !ok {
		m.setStatus("还没有发现任何节点", statusErr)
		return m, nil
	}
	// 最终能不能送到，由拨号结果说了算，这里只挡最没希望的一种：既没有广播证据、
	// 也没有手动登记的地址。那说明它广播过之后静默了，拨过去大概率白等三秒——
	// 「临时会话，走了就走」本来就该是这个样子。
	//
	// 手动地址不在此列：它永不自动过期，对端可能只是没在广播（组播坏掉的环境正是
	// 如此），值得拨一次。早先这里挡的是「不在线」一个条件，于是 /connect 连上的
	// 对端永远被判离线、回车直接被挡回来，把组播失效时唯一的通路废掉了。
	if !cur.online && !cur.peer.HasManual() {
		m.setStatus(cur.peer.Name+" 当前不在线", statusErr)
		return m, nil
	}

	target := cur.peer
	at := time.Now()
	m.input.Reset()
	m.chatTop = -1 // 发完自动跳到底部
	m.setStatus("发送中…", statusInfo)

	// 拨号与投递都在注入的 Send 里完成，界面不接触 net.Dial；这里只把它塞进
	// tea.Cmd，让阻塞发生在事件循环之外。先取出函数值，避免闭包拖住整个 Model。
	send := m.deps.Send
	return m, func() tea.Msg {
		reach, err := send(target, text)
		return sentMsg{toID: target.ID, body: text, at: at, reach: reach, err: err}
	}
}

// runCommand 处理以 / 开头的输入。
//
// 目前只有 /connect：组播坏掉时它是唯一能接上对端的方式（VPN 劫持组播、Wi-Fi
// 接入点丢弃组播、VMware 不转发组播，见 docs/troubleshooting.md）。
func (m Model) runCommand(text string) (tea.Model, tea.Cmd) {
	cmd, rest, _ := strings.Cut(text, " ")

	switch cmd {
	case "/connect":
		addr := strings.TrimSpace(rest)
		if addr == "" {
			m.setStatus("用法：/connect ip:port", statusErr)
			return m, nil
		}
		m.input.Reset()
		m.setStatus("连接中…", statusInfo)

		// 拨号同样要离开事件循环，否则界面会卡到连接超时为止。
		connect := m.deps.Connect
		return m, func() tea.Msg {
			p, err := connect(addr)
			return connectedMsg{addr: addr, p: p, err: err}
		}

	default:
		m.setStatus("未知命令："+cmd, statusErr)
		return m, nil
	}
}

// selectByID 把选中项移到指定节点上，没有这个节点就保持不动。
func (m *Model) selectByID(id string) {
	for i, n := range m.nodes {
		if n.peer.ID == id {
			m.sel = i
			return
		}
	}
}

// seedHistory 把磁盘上的旧消息补进会话，每个对端只做一次。
//
// 只在该对端还没有任何会话记录时补：本轮已经收到的实时消息优先级更高，把旧记录插
// 到前面会让顺序看起来错乱。
func (m *Model) seedHistory(peers []peer.Peer) {
	if m.deps.History == nil {
		return
	}

	for _, p := range peers {
		if m.loaded[p.ID] {
			continue
		}
		m.loaded[p.ID] = true

		if len(m.chat[p.ID]) > 0 {
			continue
		}
		entries := m.deps.History(p.ID)
		if len(entries) == 0 {
			continue
		}

		out := make([]chatEntry, 0, len(entries))
		for _, e := range entries {
			entry := chatEntry{at: e.At, self: e.Self, body: e.Body}
			if !e.Self {
				entry.fromID = p.ID
			}
			out = append(out, entry)
		}
		if len(out) > maxChatEntries {
			out = out[len(out)-maxChatEntries:]
		}
		m.chat[p.ID] = out
	}
}

// setStatus 更新状态栏文字与颜色。
func (m *Model) setStatus(text string, kind statusKind) {
	m.status = text
	m.statusKind = kind
}

// selected 返回当前选中的节点。
func (m Model) selected() (node, bool) {
	if m.sel < 0 || m.sel >= len(m.nodes) {
		return node{}, false
	}
	return m.nodes[m.sel], true
}

// refresh 重建节点列表。
//
// 在线判据是"最近还在广播"，不是"在不在节点表里"。这个区别是必需的：手动添加的
// 地址永不于过期，按表判断会让这类节点永远显示在线，哪怕对方早就关机。
func (m *Model) refresh() {
	snapshot := m.deps.Store.Snapshot()
	now := time.Now()

	onlineIDs := make(map[string]struct{}, len(snapshot))
	for _, p := range snapshot {
		m.known[p.ID] = p
		if p.Online(now, m.deps.OnlineTimeout) {
			onlineIDs[p.ID] = struct{}{}
		}
	}

	// 先把磁盘上的旧消息补进来，再决定列表长什么样。
	m.seedHistory(snapshot)

	var offline []peer.Peer
	for id, p := range m.known {
		if _, ok := onlineIDs[id]; !ok {
			offline = append(offline, p)
		}
	}
	sort.Slice(offline, func(i, j int) bool {
		return offline[i].LastSeen().After(offline[j].LastSeen())
	})
	if len(offline) > maxOfflineShown {
		m.pruneKnown(onlineIDs, offline[maxOfflineShown:])
	}

	selectedID := ""
	if cur, ok := m.selected(); ok {
		selectedID = cur.peer.ID
	}

	nodes := make([]node, 0, len(m.known))
	for _, p := range m.known {
		_, online := onlineIDs[p.ID]
		nodes = append(nodes, node{peer: p, online: online, unread: m.unread[p.ID]})
	}

	// 在线节点按名字排序，让列表不会因为宣告顺序而每秒抖动。
	sort.SliceStable(nodes, func(i, j int) bool {
		if nodes[i].online != nodes[j].online {
			return nodes[i].online
		}
		return strings.ToLower(nodeName(nodes[i])) < strings.ToLower(nodeName(nodes[j]))
	})

	m.nodes = nodes

	// 选中项跟着 ID 走，而不是跟着下标。
	m.sel = 0
	if selectedID != "" {
		for i, n := range m.nodes {
			if n.peer.ID == selectedID {
				m.sel = i
				break
			}
		}
	}
	if m.sel >= len(m.nodes) {
		m.sel = len(m.nodes) - 1
	}
	if m.sel < 0 {
		m.sel = 0
	}
	if m.chatTop >= 0 {
		if cur, ok := m.selected(); ok {
			if n := len(m.chat[cur.peer.ID]); m.chatTop >= n {
				m.chatTop = -1
			}
		} else {
			m.chatTop = -1
		}
	}
}

// pruneKnown 从"见过"表里删掉不再展示的离线节点。
func (m *Model) pruneKnown(onlineIDs map[string]struct{}, dropped []peer.Peer) {
	for _, p := range dropped {
		if _, ok := onlineIDs[p.ID]; !ok {
			delete(m.known, p.ID)
		}
	}
	if len(m.known) <= maxKnown {
		return
	}
	// 还是超了就再按最后一次见到的时间清一批。
	type kv struct {
		id string
		at time.Time
	}
	all := make([]kv, 0, len(m.known))
	for id, p := range m.known {
		all = append(all, kv{id: id, at: p.LastSeen()})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at.After(all[j].at) })
	for i := maxKnown; i < len(all); i++ {
		delete(m.known, all[i].id)
	}
}

// appendChat 追加一条会话记录，并裁掉过老的历史。
func (m *Model) appendChat(key string, e chatEntry) {
	entries := append(m.chat[key], e)
	if n := len(entries); n > maxChatEntries {
		entries = append([]chatEntry(nil), entries[n-maxChatEntries:]...)
	}
	m.chat[key] = entries
}

// nodeName 返回节点用于排序和展示的名字。
func nodeName(n node) string {
	if n.peer.Name != "" {
		return n.peer.Name
	}
	return identity.ShortID(n.peer.ID)
}

// senderLabel 返回会话里显示用的发送者名字：有名字就用名字，没有就退回短 ID。
func (m Model) senderLabel(id string) string {
	if p, ok := m.known[id]; ok && p.Name != "" {
		return p.Name
	}
	return identity.ShortID(id)
}
