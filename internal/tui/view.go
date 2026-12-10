package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
)

// 配色：深底 + 克制的紫。大面积着色只允许出现在顶栏一处，其余靠文字层级
// 和极细的分隔线做区分。
//
// 字形上有一条硬规矩，写在这里是因为它比配色更容易被后来的改动破坏：
//
//	界面里只允许出现 ASCII 和东亚宽字符（中文），**不许出现「不确定宽度」的符号**。
//
// 原因：这类符号（◆ │ ─ ▌ › · … ↑ ↓ 都是）到底占一格还是两格，取决于终端用什么
// 字体、以及它的 locale——同一个二进制在不同机器上宽度不一样。而本界面的每一行都是
// 按 lipgloss 算出来的宽度补空格补到刚好铺满的，宽度一错就整行错位：右边框时有时无、
// 顶栏右侧的名字对不齐、甚至整行折行把画面挤歪。ASCII 和汉字没有这个问题（一个确定
// 一格、一个确定两格），所以边框用 | 和 -，选中用 >，省略号用 ..。
//
// 想要好看一点的线条，先确认目标终端的实际宽度，再考虑换回来——不要凭字体预览就换。
var (
	colText     = lipgloss.Color("#EDEAF7")
	colDim      = lipgloss.Color("#8B8799")
	colFaint    = lipgloss.Color("#5D5970")
	colPurple   = lipgloss.Color("#9B8BFF")
	colLavender = lipgloss.Color("#B4A9F5")
	colBar      = lipgloss.Color("#6C5CE7")
	colPill     = lipgloss.Color("#1FA257")
	colPanel    = lipgloss.Color("#12101D")
	colCard     = lipgloss.Color("#1B1730")
	colGreen    = lipgloss.Color("#5DE39A")
	colRed      = lipgloss.Color("#F2637B")
	colRule     = lipgloss.Color("#221E37")
)

var (
	styleDim      = lipgloss.NewStyle().Foreground(colDim)
	styleFaint    = lipgloss.NewStyle().Foreground(colFaint)
	stylePurple   = lipgloss.NewStyle().Foreground(colPurple)
	styleLavender = lipgloss.NewStyle().Foreground(colLavender)
	styleGreen    = lipgloss.NewStyle().Foreground(colGreen)
	styleRed      = lipgloss.NewStyle().Foreground(colRed)
	styleRule     = lipgloss.NewStyle().Foreground(colRule)
	styleTitle    = lipgloss.NewStyle().Foreground(colDim).Bold(true)
	styleCard     = lipgloss.NewStyle().Background(colCard)
	stylePanel    = lipgloss.NewStyle().Background(colPanel)
	styleBar      = lipgloss.NewStyle().Background(colBar).Foreground(colText).Bold(true)
)

// 布局常量。
const (
	// headerRows 是顶栏高度（行）。
	//
	// 之所以还是 1：终端的一个格子就是一整行，没有半个，所以文字只能整行地落在某
	// 一行上。把顶栏做成 2 行而文字只有一行高，看起来就是一条空掉半截的色带；要让
	// 字真的撑满两行，只能拿 ▀▄█ 手写一套两行高的像素字，那是另一件事。
	//
	// 文字所在行按 (headerRows-1)/2 算，所以这个值取奇数时字才是真正居中的。
	headerRows = 1

	// reservedLines 是顶栏、输入行、状态栏一共占掉的行数。
	reservedLines = headerRows + 2
	minPeerPane   = 20 // 左栏在窄终端下的下限
	peerPaneMax   = 32 // 左栏在宽终端下的上限
)

// seg 是一段带样式的文字。一行的几个部分需要不同颜色时用它。
type seg struct {
	text  string
	style lipgloss.Style
}

// vline 是一行待渲染内容。
//
// 只有一种样式时用 text/style；需要"名字紫、时间灰"这种分段着色时用 segs。
// 宽度一律在渲染时补齐，这样背景色能覆盖到整行，不会因为"先补空格再套样式"
// 的顺序问题留下断层。
type vline struct {
	text  string
	style lipgloss.Style
	segs  []seg
}

func (l vline) render(w int) string {
	if len(l.segs) == 0 {
		return l.style.Render(fit(l.text, w))
	}

	var b strings.Builder
	used := 0
	for _, s := range l.segs {
		b.WriteString(s.style.Render(s.text))
		used += lipgloss.Width(s.text)
	}
	if w > used {
		b.WriteString(stylePanel.Render(strings.Repeat(" ", w-used)))
	}
	return b.String()
}

// View 渲染整个界面。
//
// 输出行数必须恰好等于终端高度：多一行会让全屏界面整体滚动，看起来像画面在抖。
func (m Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return "初始化中"
	}
	if m.height <= reservedLines+4 {
		return styleDim.Render(fit("终端太小，请放大窗口", m.width))
	}

	bodyH := m.bodyHeight()
	body := lipgloss.JoinHorizontal(lipgloss.Top,
		m.renderPeers(bodyH, m.peerPaneWidth()),
		verticalRule(bodyH),
		m.renderChat(bodyH, m.chatPaneWidth()),
	)

	return lipgloss.JoinVertical(lipgloss.Left,
		m.renderHeader(),
		body,
		m.renderInput(),
		m.renderStatus(),
	)
}

// bodyHeight 返回正文区行数。
func (m Model) bodyHeight() int {
	h := m.height - reservedLines
	if h < 4 {
		h = 4
	}
	return h
}

// peerPaneWidth 在宽窄终端之间取一个合适的左栏宽度。
func (m Model) peerPaneWidth() int {
	w := m.width / 4
	if w < minPeerPane {
		w = minPeerPane
	}
	if w > peerPaneMax {
		w = peerPaneMax
	}
	if w > m.width-2 {
		w = m.width - 2
	}
	return w
}

// chatPaneWidth 返回右栏宽度，已扣掉中间那一列分隔线。
func (m Model) chatPaneWidth() int {
	w := m.width - m.peerPaneWidth() - 1
	if w < 10 {
		w = 10
	}
	return w
}

// renderHeader 渲染顶栏：品牌、服务状态、当前节点与端口。
//
// 顶栏高 headerRows 行，整块都用顶栏底色铺满，所以它看起来是一条粗色带而不是一行
// 字。文字放在哪一行由 headerRows 决定：见该常量的注释，偶数行做不到真正居中，只能
// 尽量往上放。
func (m Model) renderHeader() string {
	rows := make([]string, headerRows)
	blank := styleBar.Render(strings.Repeat(" ", m.width))
	for i := range rows {
		rows[i] = blank
	}
	rows[(headerRows-1)/2] = m.headerLine()
	return strings.Join(rows, "\n")
}

// headerLine 渲染顶栏里那一行字。
func (m Model) headerLine() string {
	left := " # GHOSTNET "
	pill := " CONNECTED "
	// 只显示名字。端口是实现细节，正常使用不需要看到它——需要的时候去看日志。
	right := m.deps.SelfName + " "

	gap := m.width - lipgloss.Width(left) - lipgloss.Width(pill) - lipgloss.Width(right)
	if gap < 1 {
		// 窄屏下退化成纯品牌栏，宁可少信息也不要破版。
		return styleBar.Render(fit(" # GHOSTNET", m.width))
	}

	return styleBar.Render(left) +
		lipgloss.NewStyle().Background(colPill).Foreground(lipgloss.Color("#FFFFFF")).Bold(true).Render(pill) +
		styleBar.Render(strings.Repeat(" ", gap)) +
		styleBar.Foreground(colLavender).Render(right)
}

// renderPeers 渲染左栏：标题、分隔线、节点卡片、底部的发现数量。
func (m Model) renderPeers(h, w int) string {
	lines := []string{
		styleTitle.Render(fit(fmt.Sprintf(" NODES - %02d", len(m.nodes)), w)),
		styleRule.Render(strings.Repeat("-", w)),
	}

	// 每张卡片两行。底栏那句"按最近说话时间排序"已经删掉：谁在上谁在下，看一眼
	// 就知道是按时间排的，专门写一行只是占地方。省下来的行还给卡片。
	slotH := h - 2
	if slotH < 2 {
		slotH = 2
	}
	visible := slotH / 2
	if visible < 1 {
		visible = 1
	}

	// 窗口从选中项反推，保证它一定在视野内。每帧重算，不需要额外存状态。
	scroll := 0
	if m.sel >= visible {
		scroll = m.sel - visible + 1
	}
	if len(m.nodes) > visible && scroll > len(m.nodes)-visible {
		scroll = len(m.nodes) - visible
	}
	if scroll < 0 {
		scroll = 0
	}

	if len(m.nodes) == 0 {
		lines = append(lines, styleFaint.Render(fit("  正在发现", w)))
	} else {
		for i := scroll; i < len(m.nodes) && i < scroll+visible; i++ {
			lines = append(lines, m.renderNodeCard(m.nodes[i], i == m.sel, w)...)
		}
	}

	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, stylePanel.Render(strings.Repeat(" ", w)))
	}
	return strings.Join(lines, "\n")
}

// renderNodeCard 渲染一张节点卡片（两行）：名字与询问状态，短 ID 与最近说话的时间。
func (m Model) renderNodeCard(n node, selected bool, w int) []string {
	base := stylePanel
	if selected {
		base = styleCard
	}

	marker := "   "
	if selected {
		marker = " > "
	}

	nameStyle := base.Foreground(colText)

	statusText, statusColor := m.probeStatus(n)

	name := nodeName(n)
	room := w - lipgloss.Width(statusText) - 5
	if m.fail[n.peer.ID] {
		// 发送失败之后一直标到这个节点下次说上话为止。放在名字前面是因为它
		// 需要被看见，而右上角那个词说的是另一件事。
		name = "! " + name
		nameStyle = base.Foreground(colRed)
		room -= 2
	}
	row1 := marker + truncate(name, room)
	gap1 := w - lipgloss.Width(row1) - lipgloss.Width(statusText) - 1
	if gap1 < 1 {
		gap1 = 1
	}
	line1 := nameStyle.Render(row1) +
		base.Render(strings.Repeat(" ", gap1)) +
		base.Foreground(statusColor).Bold(true).Render(statusText) +
		base.Render(" ")

	// 第二行：左边短 ID，右边放"未读条数"或"最近一次有来有回是多久以前"。
	// 未读更可操作，优先显示。
	left := "   " + identity.ShortID(n.peer.ID)
	room2 := w - lipgloss.Width(left) - 1
	if room2 < 0 {
		room2 = 0
	}

	var right string
	rightStyle := base.Foreground(colFaint)
	st, probed := m.probes[n.peer.ID]
	// 一分钟内的询问已经写在右上角了，再在第二行重复一次"刚刚问过"是噪音。
	probeAged := probed && !st.pending && time.Since(st.at) >= probeFresh
	switch {
	case n.unread > 0:
		right = unreadLabel(n.unread)
		rightStyle = base.Foreground(colPurple).Bold(true)
	case probeAged && st.at.After(n.peer.LastSpoke):
		// 问过也是一次交流，而且它比"上次聊天"更近，更能说明现在的情况。
		right = relTime(time.Since(st.at)) + "前问过"
	case !n.peer.LastSpoke.IsZero():
		// 只写"多久以前"。这一栏就是列表的排序依据，一个时间足够了——
		// "3m前说过话"在 20 列宽的栏里会被截成"3m前说.."，为了说清一件众所周知的
		// 事而把时间和 ID 一起挤掉，不划算。
		right = relTime(time.Since(n.peer.LastSpoke)) + "前"
	default:
		right = "从未"
	}
	right = truncate(right, room2)

	gap2 := w - lipgloss.Width(left) - lipgloss.Width(right)
	var line2 string
	if gap2 < 1 {
		line2 = base.Foreground(colFaint).Render(fit(left, w))
	} else {
		line2 = base.Foreground(colFaint).Render(left) +
			base.Render(strings.Repeat(" ", gap2)) +
			rightStyle.Render(right)
	}

	return []string{line1, line2}
}

// probeStatus 返回卡片右上角那个结论与它的颜色。
//
// 这里的每个词都对应一次真的拨号，而不是从广播里推导出来的猜测——所以没有
// "在线"这个词可用，也不需要它：问通了就是问通了，问空了就是问空了。
//
// 值得注意的是结论会过期。一次成功的询问只能证明那一刻通路是好的，所以超过
// probeFresh 之后一律退成灰色：字还是那个字，但它已经不再是一个现在时的断言。
// 具体多久以前问的写在第二行，那里本来就只放"最近一次交流"的时间。
func (m Model) probeStatus(n node) (string, lipgloss.Color) {
	st, ok := m.probes[n.peer.ID]
	switch {
	case !ok || st.at.IsZero():
		return "", colFaint
	case st.pending:
		return "询问中", colDim
	}

	fresh := time.Since(st.at) < probeFresh
	switch {
	case st.ok && fresh:
		return "可达", colGreen
	case st.ok:
		return "可达", colFaint
	case fresh:
		return "无回应", colRed
	default:
		return "无回应", colFaint
	}
}

// unreadLabel 返回未读条数的文案。
func unreadLabel(n int) string {
	return fmt.Sprintf("%d 条未读", n)
}

// verticalRule 生成一条高度为 h 的竖线。
//
// 必须自己把高度铺满：lipgloss.JoinHorizontal 对较矮的块是用空行补齐的，
// 直接传一行 "|" 会让分隔线只出现在第一行。
func verticalRule(h int) string {
	if h <= 0 {
		return ""
	}
	line := styleRule.Render("|")
	return strings.Repeat(line+"\n", h-1) + line
}

// renderChat 渲染右栏会话。
func (m Model) renderChat(h, w int) string {
	cur, ok := m.selected()

	// 没有选中节点时标题留空：左栏的 NODES - 00 和"正在发现"已经把这件事说了
	// 一遍，右栏再说一句"没有选中节点"只是重复。
	titleStyle := styleDim
	title := ""
	right := ""
	if ok {
		title = " " + nodeName(cur)
		titleStyle = lipgloss.NewStyle().Foreground(colText).Bold(true)
		// 会话栏只说一件事：你在翻历史。对方现在问不问得通，是左栏那张卡片上的
		// 信息；写在这里就成了第二个"状态"，两处不同步的时候没人知道该信哪个。
		if m.chatTop >= 0 {
			right = "HISTORY "
		}
	}

	gap := w - lipgloss.Width(title) - lipgloss.Width(right)
	if gap < 1 {
		// 窄栏里状态词会把标题挤出去，丢掉它保住标题。
		right = ""
		gap = w - lipgloss.Width(title)
	}
	if gap < 0 {
		title = truncate(title, w)
		gap = w - lipgloss.Width(title)
	}
	if gap < 0 {
		gap = 0
	}
	lines := []string{
		titleStyle.Render(title) +
			stylePanel.Render(strings.Repeat(" ", gap)) +
			styleFaint.Render(right),
		styleRule.Render(strings.Repeat("-", w)),
	}

	contentH := h - 2
	if contentH < 0 {
		contentH = 0
	}

	var body []vline
	if ok {
		body = m.chatBody(cur.peer.ID, w, contentH)
	}

	// 空会话什么都不写。以前这里有一句"还没有消息，按 Enter 发送第一条"：空的东西
	// 一眼就能看出是空的，而"回车发送"是约定俗成——同一屏上再说一遍只是噪音。
	// 一个节点都还没发现时也是这样，右栏干脆留白。
	if len(body) > 0 {
		// 消息沉底：空白全部补在上方，最新一条永远贴着输入条。
		pad := contentH - len(body)
		if pad < 0 {
			pad = 0
		}
		for i := 0; i < pad; i++ {
			lines = append(lines, stylePanel.Render(strings.Repeat(" ", w)))
		}
		for _, l := range body {
			lines = append(lines, l.render(w))
		}
	}

	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, stylePanel.Render(strings.Repeat(" ", w)))
	}
	return strings.Join(lines, "\n")
}

// chatBody 把会话条目铺成行，并按滚动锚点截出可视窗口。
func (m Model) chatBody(peerID string, w, contentH int) []vline {
	entries := m.chat[peerID]
	if len(entries) == 0 || contentH <= 0 {
		return nil
	}

	perEntry := make([][]vline, len(entries))
	for i, e := range entries {
		var prev time.Time
		if i > 0 {
			prev = entries[i-1].at
		}
		sender := ""
		if !e.self {
			sender = m.senderLabel(e.fromID)
		}
		perEntry[i] = entryLines(e, sender, prev, w, i == 0)
	}

	start := 0
	if m.chatTop >= 0 && m.chatTop < len(perEntry) {
		start = m.chatTop
	}

	var out []vline
	for i := start; i < len(perEntry); i++ {
		// 条目之间留一行空白，否则消息会糊成一片。
		if i > start {
			out = append(out, vline{text: ""})
		}
		out = append(out, perEntry[i]...)
	}

	if m.chatTop < 0 {
		if len(out) > contentH {
			out = out[len(out)-contentH:]
		}
		return out
	}
	if len(out) > contentH {
		out = out[:contentH]
	}
	return out
}

// entryLines 把一条会话记录铺成若干行：可选的日期分隔、元信息行、正文。
//
// 元信息行是"发送者 + 时间"同一行，需要两种颜色，所以用 segs 拼。
// 正文刻意不加任何底色：层级只靠名字颜色与时间灰度的对比，加底色会让每条
// 消息看起来像被选中的文本，也把右栏涂成一块色板。
func entryLines(e chatEntry, sender string, prev time.Time, w int, first bool) []vline {
	var out []vline

	if first || e.at.YearDay() != prev.YearDay() || e.at.Year() != prev.Year() {
		out = append(out, vline{text: " " + e.at.Format("2006-01-02"), style: stylePanel.Foreground(colFaint)})
		out = append(out, vline{text: " " + strings.Repeat("-", min(w-2, 24)), style: styleRule})
	}

	stamp := e.at.Format("15:04:05")
	// 发送失败的那一行也是"我"写的：它是我按下的回车，只是没送出去。
	label := "YOU"
	labelStyle := stylePanel.Foreground(colPurple).Bold(true)
	if !e.self && !e.failure {
		label = strings.ToUpper(sender)
		labelStyle = stylePanel.Foreground(colLavender).Bold(true)
	}

	// 名字与时间同占一行，名字在前。留 2 列给它们之间的空格。
	label = truncate(label, max(0, w-lipgloss.Width(stamp)-3))
	segs := []seg{
		{text: " " + label, style: labelStyle},
		{text: "  " + stamp, style: stylePanel.Foreground(colFaint)},
	}

	// 这次消息实际走的地址。vline 的 segs 分支只补齐不截断，撑出去会把整行挤歪，
	// 所以这里必须先按剩余列宽裁好。
	if addrLabel := e.reach.Label(e.self); addrLabel != "" {
		used := lipgloss.Width(" "+label) + lipgloss.Width("  "+stamp)
		if room := w - used - 2; room > 0 {
			segs = append(segs, seg{
				text:  "  " + truncate(addrLabel, room),
				style: stylePanel.Foreground(colFaint),
			})
		}
	}
	out = append(out, vline{segs: segs})

	if e.failure {
		return append(out, failureLines(e, w)...)
	}

	for _, raw := range strings.Split(e.body, "\n") {
		for _, part := range wrap(raw, w-2) {
			out = append(out, vline{text: " " + part, style: stylePanel.Foreground(colText)})
		}
	}
	return out
}

// failureLines 渲染一条没送出去的消息：原文照旧显示，前面加一个 ! 标记。
//
// 原文必须留着。它就是这个操作的结果，把它换成一句"发送失败"等于让用户重新想
// 一遍刚才写了什么；而一件事失败了，最先要保留的恰恰是那件事本身。
//
// 颜色只有两种：认证类失败是红的——它意味着对面可能根本不是你以为的那个人，
// 这是安全问题，不该和"暂时连不上"共用一个灰度。连不上和冷却都是灰的：它们
// 都会自己好。
func failureLines(e chatEntry, w int) []vline {
	color := colFaint
	serious := e.failureKind == peer.FailureAuth
	if serious {
		color = colRed
	}

	var out []vline
	for _, raw := range strings.Split(e.body, "\n") {
		for _, part := range wrap(raw, w-4) {
			out = append(out, vline{segs: []seg{
				{text: " ! ", style: stylePanel.Foreground(color).Bold(true)},
				{text: part, style: stylePanel.Foreground(color)},
			}})
		}
	}

	// 第二段：为什么没送出去。灰色那一类一句话就够；认证失败要多说一句，
	// 因为用户唯一该做的事就是别再往那儿发。
	reason := "没送出去"
	if brief := failureBrief(e.failureKind, nil); brief != "原因未知" {
		reason += " - " + brief
	}
	notes := []string{reason}
	if serious {
		notes = append(notes, "对面出示的密钥与它的 PeerID 不符，正文没有发出")
	}
	for _, note := range notes {
		for _, part := range wrap(note, w-3) {
			out = append(out, vline{text: "   " + part, style: stylePanel.Foreground(color)})
		}
	}
	if serious && e.errText != "" {
		for _, part := range wrap(e.errText, w-3) {
			out = append(out, vline{text: "   " + part, style: stylePanel.Foreground(colFaint)})
		}
	}
	return out
}

// renderInput 渲染输入行。
func (m Model) renderInput() string {
	promptColor := colPurple
	if m.focus == focusList {
		promptColor = colFaint
	}

	left := stylePanel.Foreground(promptColor).Bold(true).Render(" > ")
	text := m.input.View()
	if d := m.width - lipgloss.Width(" > ") - lipgloss.Width(text); d > 0 {
		text += strings.Repeat(" ", d)
	}
	return left + stylePanel.Render(text)
}

// renderStatus 渲染底栏：左侧的按键提示，右侧最近一次操作结果。
//
// 提示只留 Tab 一个。回车发送、上下选、翻页、Ctrl+C 退出都是约定俗成，写在这里
// 只是把用户已经知道的东西再念一遍。Tab 是例外：焦点不在左栏时上下键根本到不了
// 节点列表，没有人告诉你就永远发现不了——这是唯一必须写出来的一个键。
func (m Model) renderStatus() string {
	hints := " TAB 切换输入框 / 节点列表 "
	if lipgloss.Width(hints) > m.width {
		hints = " TAB 切换 "
	}
	if lipgloss.Width(hints) > m.width {
		hints = ""
	}

	left := styleFaint.Render(hints)
	if lipgloss.Width(hints) >= m.width {
		return left
	}

	right := ""
	if m.status != "" {
		st := styleDim
		switch m.statusKind {
		case statusOK:
			st = styleGreen
		case statusErr:
			st = styleRed
		}
		room := m.width - lipgloss.Width(hints) - 1
		if room > 4 {
			right = st.Render(truncate(m.status, room) + " ")
		}
	}

	gap := m.width - lipgloss.Width(hints) - lipgloss.Width(right)
	if gap < 0 {
		gap = 0
	}
	return left + strings.Repeat(" ", gap) + right
}

// relTime 把时长压成两三个字符，用于节点列表里的"最近活跃"。
func relTime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// fit 把 s 截断或补齐到恰好 w 个显示列。
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = truncate(s, w)
	if d := w - lipgloss.Width(s); d > 0 {
		s += strings.Repeat(" ", d)
	}
	return s
}

// truncate 把 s 截到不超过 w 个显示列，超长时以两点结尾。
//
// 按显示宽度而不是字节数计算：中文占两列，按字节截会把字切坏。
// 结尾用 ".." 而不是省略号 "…"：后者是不确定宽度的字符，在某些终端里占两列，
// 会让本就刚好铺满的行多出一格（见文件顶部那条规矩）。
func truncate(s string, w int) string {
	const ellipsis = ".."
	if w <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= w {
		return s
	}
	if w <= len(ellipsis) {
		// 宽度只够放标记，没有字符可留。
		return ellipsis[:w]
	}

	var b strings.Builder
	cur := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if cur+rw > w-len(ellipsis) { // 留两列给结尾标记
			break
		}
		b.WriteRune(r)
		cur += rw
	}
	return b.String() + ellipsis
}

// wrap 按显示宽度把一行折成多行。
func wrap(s string, w int) []string {
	if w <= 0 {
		return []string{s}
	}

	var out []string
	var b strings.Builder
	cur := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if cur+rw > w && cur > 0 {
			out = append(out, b.String())
			b.Reset()
			cur = 0
		}
		b.WriteRune(r)
		cur += rw
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}
