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
	toID    string
	body    string
	at      time.Time
	reach   peer.Reach
	failure peer.Failure
	err     error
}

// probeMsg 是一次询问的结果。
//
// at 是发起时刻，用来丢弃过期结果：同一个对端可能先后被问过两次，早先那次的
// 响应晚到不该覆盖新的结论。
type probeMsg struct {
	id  string
	at  time.Time
	err error
}

// sweepMsg 是一次开机点名：对固定联系人群发一轮询问。
type sweepMsg struct{ round int }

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
	at          time.Time
	fromID      string // 对端 PeerID；自己发的为空
	self        bool
	body        string
	failure     bool         // 这一行是发送失败的提示，不是真正的消息
	failureKind peer.Failure // 失败归类，决定这一行用哪种颜色
	errText     string       // 原始错误，只用来说明原因，不冒充消息正文
	reach       peer.Reach   // 这条消息实际走的是哪个地址
}

// node 是左栏的一行：节点本身 + 未读条数。
//
// 这里刻意不放"在线与否"这个字段。界面不维护推导出来的在线状态，只展示原始事实：
// 最后一次说过话的时间（peer.Peer.LastSpoke），以及询问过之后对方有没有回应。
type node struct {
	peer   peer.Peer
	unread int
}

// probeState 记录最近一次询问的结果。
//
// 它只活在这个进程里：重启就清零，也不落盘。询问描述的是"现在能不能问到"，不是
// 历史事实——把它记成"上次能连上"反而更容易误导人。
type probeState struct {
	at      time.Time
	pending bool // 已经问出去了，还没回话
	ok      bool // 最近一轮问通了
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
	// maxKnown 是"见过"总表的硬上限，防止长期运行后无限增长。
	maxKnown = 200

	// probeInterval 是同一个对端两轮询问之间的最短间隔。
	//
	// 询问是拨号+握手，比对端自己广播一次要贵得多。0.2 秒一次的按键扫动如果每条
	// 都拨出去，就是拿连接风暴换一个"实时"的假象。10 秒足够跟上人的操作节奏，
	// 也把最坏情况下的连接速率压到可接受。
	probeInterval = 10 * time.Second
	// probeFresh 是一次询问结果算"现在"的时长，超过之后卡片上的结论退成灰色。
	//
	// 一分钟是猜的，但方向是对的：结论越旧就越该显得可疑。真正的时间写在卡片的
	// 第二行，那里本来就只放"最近一次交流是多久以前"。
	probeFresh = time.Minute
	// probeConcurrency 是同时在飞的询问上限。
	//
	// 开机点名要一次问几十个固定联系人，不限并发就会在同一瞬间开几十条连接。
	probeConcurrency = 8

	// sweepFirstDelay / sweepSecondDelay 是开机两轮点名的时刻。
	//
	// 两轮而不是一轮：刚启动时组播监听往往还没热起来，第一轮常常全部问空；隔
	// 二十秒再确认一次，代价是每个联系人多一条连接，换来的是"没回应"这个结论
	// 更可信。
	sweepFirstDelay  = 5 * time.Second
	sweepSecondDelay = 20 * time.Second
	// sweepRounds 是开机点名的轮数。
	sweepRounds = 2
)

// Deps 是界面的外部依赖。
type Deps struct {
	SelfID   string
	SelfName string
	Port     uint16
	Store    *peer.Store        // 只读，周期性取快照
	Inbox    <-chan IncomingMsg // 网络层投递入站消息
	Quit     func()             // 请求整个进程停止

	// Send 把一条消息投递给目标节点。拨号、超时、加密握手都在这个函数里，界面只
	// 负责把返回的结果变成一行提示——它不碰 net.Dial，也不碰 internal/secure。
	// 调用发生在 tea.Cmd 的 goroutine 里，因此允许阻塞。
	//
	// 返回的 Reach 描述实际走的地址，Failure 是给用户看的失败归类，error 是丢给
	// 日志的原始错误。成功时 Failure 为 FailureNone。
	Send func(to peer.Peer, body string) (peer.Reach, peer.Failure, error)

	// Probe 询问一次"你还在吗"：只拨号、握手、断开，不发消息。
	//
	// 这是界面唯一能主动确认可达性的手段，所以必须便宜、必须限流。返回 nil 表示
	// 对方真的应答了；返回错误表示这次没问通——但"问不通"和"对方不存在"是两件
	// 事，界面上要分开说。
	Probe func(to peer.Peer) error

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

	// probes 是每个对端最近一次询问的结果。它不参与排序——排序只看 LastSpoke，
	// 那是成功说过话的事实；询问成功只说明"此刻问得到"。
	probes map[string]probeState
	// probeSem 限制同时在飞的询问数量。Model 是按值传递的，所以信号量必须是
	// 共享的引用类型，否则每个副本都会看到一条空通道。
	probeSem chan struct{}

	// fail 记着哪些节点上次没发出去。标在列表上，直到下一次发送成功或者收到
	// 对方的消息为止。
	fail map[string]bool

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
		d.Send = func(peer.Peer, string) (peer.Reach, peer.Failure, error) {
			return peer.Reach{}, peer.FailureNone, errors.New("发送功能未初始化")
		}
	}
	if d.Probe == nil {
		d.Probe = func(peer.Peer) error { return errors.New("询问功能未初始化") }
	}
	if d.Connect == nil {
		d.Connect = func(string) (peer.Peer, error) { return peer.Peer{}, errors.New("手动连接未初始化") }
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
		deps:     d,
		input:    ti,
		known:    make(map[string]peer.Peer),
		chat:     make(map[string][]chatEntry),
		unread:   make(map[string]int),
		loaded:   make(map[string]bool),
		probes:   make(map[string]probeState),
		probeSem: make(chan struct{}, probeConcurrency),
		fail:     make(map[string]bool),
		chatTop:  -1,
		focus:    focusInput,
		// 初始不写状态文字：左栏的"正在发现…"和会话区空态已经把这件事说清楚了。
		// 状态栏留给操作反馈，免得一条永远不会自己消失的提示长驻在那里。
		status: "",
	}
}

// Init 启动光标闪烁、第一轮 tick、入站消息泵和开机点名。
func (m Model) Init() tea.Cmd {
	return tea.Batch(
		textinput.Blink,
		m.tick(),
		waitIncoming(m.deps.Inbox),
		sweepAfter(sweepFirstDelay, 1),
	)
}

// sweepAfter 安排一轮开机点名。
func sweepAfter(d time.Duration, round int) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return sweepMsg{round: round} })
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
		// 收到消息是这个节点能给出的最强证据，之前那次发送失败可以撤掉了。
		delete(m.fail, msg.FromID)
		m.appendChat(msg.FromID, chatEntry{at: time.Now(), fromID: msg.FromID, body: msg.Body, reach: msg.Reach})
		m.refresh()
		return m, waitIncoming(m.deps.Inbox)

	case sentMsg:
		if msg.err != nil {
			m.fail[msg.toID] = true
			m.appendChat(msg.toID, chatEntry{
				at:          msg.at,
				body:        msg.body,
				failure:     true,
				failureKind: msg.failure,
				errText:     msg.err.Error(),
			})
			m.setStatus("发送失败："+failureBrief(msg.failure, msg.err), statusErr)
			// 把没送出去的正文放回输入框。
			//
			// 收件人已经在失败提示里写清楚了，正文再打一遍纯属浪费——组播坏掉的
			// 环境里连续失败几次很常见，丢失输入是最容易让人放弃这个工具的一种
			// 毛病。只在输入框为空时放回，免得覆盖用户正在写的新内容。
			if m.input.Value() == "" {
				m.input.SetValue(msg.body)
				m.input.CursorEnd()
			}
			m.refresh()
			return m, nil
		}
		delete(m.fail, msg.toID)
		m.appendChat(msg.toID, chatEntry{at: msg.at, self: true, body: msg.body, reach: msg.reach})
		status := "已发送"
		if addr := msg.reach.Actual.Addr; addr != "" {
			status += " · " + addr
		}
		m.setStatus(status, statusOK)
		// 立刻刷新一次：LastSpoke 刚刚变了，列表顺序应该跟着变，不必等下一秒的
		// tick。
		m.refresh()
		return m, nil

	case probeMsg:
		m.applyProbe(msg)
		return m, nil

	case sweepMsg:
		m.refresh()
		return m, m.sweep(msg.round)

	case connectedMsg:
		if msg.err != nil {
			m.setStatus("连接失败："+msg.err.Error(), statusErr)
			return m, nil
		}
		m.refresh()
		m.selectByID(msg.p.ID)
		m.setStatus("已连接 "+nodeName(node{peer: msg.p}), statusOK)
		// 手动连接成功本身已经证明了可达，记一笔让卡片上的词与事实一致。
		return m, m.probe(msg.p)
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
		// 回车是"我要跟这个人说话"，是唯一一次明确的意图表达——上下扫动列表时
		// 一个字节都不发出去，全都等这个动作。顺手问一句"你还在吗"：一次拨号
		// 换来的信息比界面上任何推导出来的状态都可靠。
		m.focus = focusInput
		cmds := []tea.Cmd{m.input.Focus()}
		if cur, ok := m.selected(); ok {
			if c := m.probe(cur.peer); c != nil {
				cmds = append(cmds, c)
			}
		}
		return m, tea.Batch(cmds...)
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

	target := cur.peer
	at := time.Now()
	m.input.Reset()
	m.chatTop = -1 // 发完自动跳到底部
	m.setStatus("发送中…", statusInfo)

	// 拨号与投递都在注入的 Send 里完成，界面不接触 net.Dial；这里只把它塞进
	// tea.Cmd，让阻塞发生在事件循环之外。先取出函数值，避免闭包拖住整个 Model。
	send := m.deps.Send
	return m, func() tea.Msg {
		reach, failure, err := send(target, text)
		return sentMsg{toID: target.ID, body: text, at: at, reach: reach, failure: failure, err: err}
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

// probe 发起一次询问，返回 nil 表示这次不问。
//
// 限流只在这里做，而且不需要锁：probe 全部在事件循环的 goroutine 里被调用，
// pending 保证同一个对端不会同时有两条连接在飞，at 保证十秒内不会反复问。
//
// 真正拨号的 goroutine 由调用方通过 tea.Cmd 启动，因此不占用事件循环。
func (m *Model) probe(p peer.Peer) tea.Cmd {
	if p.ID == "" {
		return nil
	}
	if st, ok := m.probes[p.ID]; ok {
		if st.pending {
			return nil
		}
		if time.Since(st.at) < probeInterval {
			return nil
		}
	}
	at := time.Now()
	m.probes[p.ID] = probeState{at: at, pending: true}

	fn := m.deps.Probe
	sem := m.probeSem
	id := p.ID
	return func() tea.Msg {
		// 排队在这里等，不在事件循环里等。单个询问本身有拨号超时，所以这里的
		// 等待有上界。
		sem <- struct{}{}
		defer func() { <-sem }()
		return probeMsg{id: id, at: at, err: fn(p)}
	}
}

// applyProbe 记下一次询问的结果。过期的结果直接丢弃。
func (m *Model) applyProbe(msg probeMsg) {
	st, ok := m.probes[msg.id]
	if !ok || !st.at.Equal(msg.at) {
		return
	}
	st.pending = false
	st.ok = msg.err == nil
	m.probes[msg.id] = st
}

// sweep 对固定联系人群发一轮询问。
//
// 只问固定联系人：广播里的节点刚刚才出过声，再问一遍是白花一条连接；而有手动
// 地址的节点可能从来不广播（组播被 VPN 劫持、Wi-Fi 接入点丢组播、跨网段），开机
// 时恰恰最该确认它们还在不在。
func (m *Model) sweep(round int) tea.Cmd {
	cmds := m.sweepOnce()
	if round < sweepRounds {
		cmds = append(cmds, sweepAfter(sweepSecondDelay-sweepFirstDelay, round+1))
	}
	return tea.Batch(cmds...)
}

// sweepOnce 对固定联系人群发一轮询问，不安排下一轮。
func (m *Model) sweepOnce() []tea.Cmd {
	var cmds []tea.Cmd
	for _, p := range m.pinnedPeers() {
		if c := m.probe(p); c != nil {
			cmds = append(cmds, c)
		}
	}
	return cmds
}

// pinnedPeers 返回节点表里有手动地址的节点。
func (m Model) pinnedPeers() []peer.Peer {
	snapshot := m.deps.Store.Snapshot()
	out := make([]peer.Peer, 0, len(snapshot))
	for _, p := range snapshot {
		if p.HasManual() {
			out = append(out, p)
		}
	}
	// 快照顺序来自 map 遍历，排一下让开机点名的拨号顺序稳定。
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// failureBrief 把失败归类翻成一句人话。
//
// 原始错误仍然留在会话行里——它包含地址和具体失败点，排障时有用；这里只求一眼
// 看懂。
func failureBrief(f peer.Failure, err error) string {
	switch f {
	case peer.FailureAuth:
		return "身份对不上"
	case peer.FailureCooldown:
		return "刚刚失败过，还在冷却"
	case peer.FailureUnreachable:
		return "连不上"
	}
	if err != nil {
		return err.Error()
	}
	return "原因未知"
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
// 界面不推导"在线"这个状态，所以这里也没有判据可言：列表只装节点本身，排序只看
// 最后一次成功说话的时间。询问结果（可达 / 无回应）单独记在 probes 里，只用于在
// 行尾补一句说明，**绝不参与排序**——一个刚被问空的联系人如果因此掉到列表底部，
// 用户按的名字就会在手指底下跳走。
func (m *Model) refresh() {
	snapshot := m.deps.Store.Snapshot()

	for _, p := range snapshot {
		m.known[p.ID] = p
	}

	// 先把磁盘上的旧消息补进来，再决定列表长什么样。
	m.seedHistory(snapshot)

	m.pruneKnown()

	selectedID := ""
	if cur, ok := m.selected(); ok {
		selectedID = cur.peer.ID
	}

	nodes := make([]node, 0, len(m.known))
	for _, p := range m.known {
		nodes = append(nodes, node{peer: p, unread: m.unread[p.ID]})
	}

	// 排序：最近说过话的在前，同样久没说话的按名字。
	//
	// 两个键都是稳定的事实，不会因为宣告包的到达顺序而每秒抖动；真正会变的时间
	// 只在有人说话时才变，那时列表动一下是应该的。
	sort.SliceStable(nodes, func(i, j int) bool {
		ti, tj := nodes[i].peer.LastSpoke, nodes[j].peer.LastSpoke
		if !ti.Equal(tj) {
			return ti.After(tj)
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

// pruneKnown 把"见过"表裁到 maxKnown 以内，砍掉最久没说过话的那些。
//
// 广播来的节点自己会过期（静默十秒就掉出节点表），所以这里主要是兜住长期运行下
// 的内存；手动添加的地址永不过期，正是最需要这个上限的那一类。
func (m *Model) pruneKnown() {
	if len(m.known) <= maxKnown {
		return
	}
	type kv struct {
		id string
		at time.Time
	}
	all := make([]kv, 0, len(m.known))
	for id, p := range m.known {
		at := p.LastSpoke
		if at.IsZero() {
			at = p.LastSeen()
		}
		all = append(all, kv{id: id, at: at})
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
