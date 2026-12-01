package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/ziranviperis/ghostnet/internal/identity"
)

// 配色：深底 + 克制的紫。大面积只允许出现在顶栏和输入条两处，其余靠文字层级
// 和极细的分隔线做区分——堆满彩色块会把终端界面做成管理面板。
var (
	colText     = lipgloss.Color("#E8E6F0")
	colDim      = lipgloss.Color("#8E89A8")
	colFaint    = lipgloss.Color("#5A5570")
	colPurple   = lipgloss.Color("#8B7CF6")
	colLavender = lipgloss.Color("#B4A9F5")
	colBar      = lipgloss.Color("#2A2350")
	colPanel    = lipgloss.Color("#171430")
	colCard     = lipgloss.Color("#221C3D")
	colGreen    = lipgloss.Color("#3DD68C")
	colRed      = lipgloss.Color("#F2637B")
	colRule     = lipgloss.Color("#2E2947")
)

var (
	styleText     = lipgloss.NewStyle().Foreground(colText)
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
	reservedLines = 3  // 头部 + 输入 + 状态栏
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
// 只有一种样式时用 text/style；需要"时间淡、发送者有色"这种分段着色时用 segs。
// 宽度一律在渲染时补齐，这样背景色能覆盖到整行，不会因为"先补空格再套样式"的
// 顺序问题留下断层。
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
		b.WriteString(strings.Repeat(" ", w-used))
	}
	return b.String()
}

// View 渲染整个界面。
//
// 输出行数必须恰好等于终端高度：多一行会让全屏界面整体滚动，看起来像画面在抖。
func (m Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return "初始化中…"
	}
	if m.height < 6 {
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
func (m Model) renderHeader() string {
	left := " ◆ GHOSTNET "
	pill := " LISTENING "
	right := m.deps.SelfName + " · :" + strconv.Itoa(int(m.deps.Port)) + " "

	gap := m.width - lipgloss.Width(left) - lipgloss.Width(pill) - lipgloss.Width(right)
	if gap < 1 {
		// 窄屏下退化成纯品牌栏，宁可少信息也不要破版。
		return styleBar.Render(fit(" ◆ GHOSTNET", m.width))
	}

	return styleBar.Render(left) +
		stylePanel.Foreground(colGreen).Bold(true).Render(pill) +
		styleBar.Render(strings.Repeat(" ", gap)) +
		styleBar.Foreground(colLavender).Render(right)
}

// renderPeers 渲染左栏：标题、分隔线、节点卡片、底部的发现数量。
func (m Model) renderPeers(h, w int) string {
	onlineCount := 0
	for _, n := range m.nodes {
		if n.online {
			onlineCount++
		}
	}

	lines := []string{
		styleTitle.Render(fit(fmt.Sprintf(" NODES · %02d", onlineCount), w)),
		styleRule.Render(strings.Repeat("─", w)),
	}

	// 每张卡片两行；底部留一行给 "N nodes discovered"。
	slotH := h - 3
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
		lines = append(lines, styleFaint.Render(fit("  正在发现…", w)))
	} else {
		for i := scroll; i < len(m.nodes) && i < scroll+visible; i++ {
			lines = append(lines, m.renderNodeCard(m.nodes[i], i == m.sel, w)...)
		}
	}

	for len(lines) < h-1 {
		lines = append(lines, stylePanel.Render(strings.Repeat(" ", w)))
	}

	word := "nodes"
	if len(m.nodes) == 1 {
		word = "node"
	}
	lines = append(lines, styleFaint.Render(fit(fmt.Sprintf(" %d %s discovered", len(m.nodes), word), w)))

	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, strings.Repeat(" ", w))
	}
	return strings.Join(lines, "\n")
}

// renderNodeCard 渲染一张节点卡片（两行）：名字与在线状态，短 ID 与未读/最近活跃。
func (m Model) renderNodeCard(n node, selected bool, w int) []string {
	base := stylePanel
	if selected {
		base = styleCard
	}

	marker := "   "
	if selected {
		marker = " ▌ "
	}

	nameStyle := base.Foreground(colText)
	if !n.online {
		nameStyle = base.Foreground(colDim)
	}

	statusText := "OFFLINE"
	statusColor := colFaint
	if n.online {
		statusText = "ONLINE"
		statusColor = colGreen
	}

	row1 := marker + truncate(nodeName(n), w-len(statusText)-5)
	gap1 := w - lipgloss.Width(row1) - len(statusText) - 1
	if gap1 < 1 {
		gap1 = 1
	}
	line1 := nameStyle.Render(row1) +
		base.Render(strings.Repeat(" ", gap1)) +
		base.Foreground(statusColor).Bold(true).Render(statusText) +
		base.Render(" ")

	// 第二行：左边短 ID，右边放"未读条数"或"最近活跃"。未读更可操作，优先显示。
	left := "   " + identity.ShortID(n.peer.ID)

	var right string
	rightStyle := base.Foreground(colFaint)
	if n.unread > 0 {
		right = fmt.Sprintf("%d new ", n.unread)
		rightStyle = base.Foreground(colPurple).Bold(true)
	} else {
		ago := time.Since(n.peer.LastSeen)
		right = relTime(ago) + " "
	}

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

// verticalRule 生成一条高度为 h 的竖线。
//
// 必须自己把高度铺满：lipgloss.JoinHorizontal 对较矮的块是用空行补齐的，
// 直接传一行 "│" 会让分隔线只出现在第一行。
func verticalRule(h int) string {
	if h <= 0 {
		return ""
	}
	line := styleRule.Render("│")
	return strings.Repeat(line+"\n", h-1) + line
}

// renderChat 渲染右栏会话。
func (m Model) renderChat(h, w int) string {
	cur, ok := m.selected()

	titleStyle := styleDim
	title := " 没有选中节点"
	right := ""
	if ok {
		title = " " + nodeName(cur)
		titleStyle = lipgloss.NewStyle().Foreground(colText).Bold(true)
		switch {
		case m.chatTop >= 0:
			right = "HISTORY · PGDN 恢复 "
		case cur.online:
			right = "SESSION ACTIVE "
		default:
			right = "OFFLINE "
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
		styleRule.Render(strings.Repeat("─", w)),
	}

	contentH := h - 2
	if contentH < 0 {
		contentH = 0
	}

	var body []vline
	if ok {
		body = m.chatBody(cur.peer.ID, w, contentH)
	}

	if len(body) == 0 {
		// 空会话：把提示放在垂直中部，而不是贴着底部。
		hint := " 还没有消息，按 Enter 发送第一条"
		if !ok {
			hint = " 等待发现局域网内的其他节点"
		}
		pad := (contentH - 1) / 2
		if pad < 0 {
			pad = 0
		}
		for i := 0; i < pad; i++ {
			lines = append(lines, "")
		}
		lines = append(lines, styleFaint.Render(fit(hint, w)))
	} else {
		// 消息沉底：空白全部补在上方，最新的永远贴着输入框。
		pad := contentH - len(body)
		if pad < 0 {
			pad = 0
		}
		for i := 0; i < pad; i++ {
			lines = append(lines, "")
		}
		for _, l := range body {
			lines = append(lines, l.render(w))
		}
	}

	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, "")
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
		// 条目之间留一行空白，否则时间、发送者、正文会糊成一片。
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

// entryLines 把一条会话记录铺成若干行：可选的日期分隔、元信息行、缩进的正文。
//
// 正文刻意不加整行背景：那会让每条消息看起来像被全选中的文本，也把整个右栏
// 涂成一块蓝。层级靠"时间淡、发送者有色、正文缩进"来表达。
func entryLines(e chatEntry, sender string, prev time.Time, w int, first bool) []vline {
	var out []vline

	if first || e.at.YearDay() != prev.YearDay() || e.at.Year() != prev.Year() {
		out = append(out, vline{text: " " + e.at.Format("2006-01-02"), style: styleFaint})
		out = append(out, vline{text: " " + strings.Repeat("─", min(w-2, 24)), style: styleRule})
	}

	// 元信息行：时间（低对比）+ 发送者（强调色）。
	stamp := " " + e.at.Format("15:04:05")
	if e.failure {
		out = append(out, vline{text: stamp + "  " + truncate("发送失败", max(0, w-lipgloss.Width(stamp)-2)), style: styleFaint})
		for _, part := range wrap(e.body, w-4) {
			out = append(out, vline{text: "    " + part, style: styleRed})
		}
		return out
	}

	label := "YOU"
	labelStyle := stylePurple.Bold(true)
	if !e.self {
		label = strings.ToUpper(sender)
		labelStyle = styleLavender.Bold(true)
	}

	room := w - lipgloss.Width(stamp) - 2
	out = append(out, vline{segs: []seg{
		{text: stamp, style: styleFaint},
		{text: "  ", style: styleText},
		{text: truncate(label, max(0, room)), style: labelStyle},
	}})

	for _, raw := range strings.Split(e.body, "\n") {
		for _, part := range wrap(raw, w-4) {
			out = append(out, vline{text: "    " + part, style: styleText})
		}
	}
	return out
}

// renderInput 渲染输入条：整宽底色，与上方会话区形成一条明确的带。
func (m Model) renderInput() string {
	promptColor := colPurple
	textStyle := stylePanel.Foreground(colText)
	if m.focus == focusList {
		// 焦点不在输入框时连文字一起压暗：只换提示符的颜色太不明显，
		// 用户按了 Tab 之后应该一眼看出"现在打字不会发出去"。
		promptColor = colFaint
		textStyle = stylePanel.Foreground(colFaint)
	}

	prompt := " › "
	left := stylePanel.Foreground(promptColor).Bold(true).Render(prompt)

	text := m.input.View()
	if d := m.width - lipgloss.Width(prompt) - lipgloss.Width(text); d > 0 {
		text += strings.Repeat(" ", d)
	}
	return left + textStyle.Render(text)
}

// renderStatus 渲染底栏：左侧固定提示，右侧最近一次操作结果。
func (m Model) renderStatus() string {
	hints := " ENTER 发送 · TAB 切换 · ↑↓ 选择 · PGUP/PGDN 滚动 · CTRL+C 退出 "
	if lipgloss.Width(hints) > m.width {
		hints = " TAB 切换 · CTRL+C 退出 "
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

// truncate 把 s 截到不超过 w 个显示列，超长时以省略号结尾。
//
// 按显示宽度而不是字节数计算：中文占两列，按字节截会把字切坏。
func truncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= w {
		return s
	}

	var b strings.Builder
	cur := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if cur+rw > w-1 { // 留一列给省略号
			break
		}
		b.WriteRune(r)
		cur += rw
	}
	return b.String() + "…"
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
