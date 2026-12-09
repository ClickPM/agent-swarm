package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"agent-swarm/swarmctl/internal/envdetect"
	"agent-swarm/swarmctl/internal/router"
	"agent-swarm/swarmctl/internal/store"
)

var (
	cFg     = lipgloss.AdaptiveColor{Light: "#16181c", Dark: "#e7e9ec"}
	cFg2    = lipgloss.AdaptiveColor{Light: "#4d545e", Dark: "#a6adb8"}
	cFg3    = lipgloss.AdaptiveColor{Light: "#69707b", Dark: "#7f8794"}
	cLine   = lipgloss.AdaptiveColor{Light: "#e3e5e9", Dark: "#30343b"}
	cAccent = lipgloss.AdaptiveColor{Light: "#4f5bd5", Dark: "#8b95ff"}
	cOk     = lipgloss.AdaptiveColor{Light: "#178a4c", Dark: "#4ade80"}
	cWarn   = lipgloss.AdaptiveColor{Light: "#a85f00", Dark: "#fbbf24"}
	cBad    = lipgloss.AdaptiveColor{Light: "#cc2b2b", Dark: "#f87171"}
	hue1    = lipgloss.AdaptiveColor{Light: "#7c3aed", Dark: "#b39dff"}
	hue2    = lipgloss.AdaptiveColor{Light: "#0369a1", Dark: "#5fb8f0"}
	hue3    = lipgloss.AdaptiveColor{Light: "#047857", Dark: "#45d19a"}
	hue4    = lipgloss.AdaptiveColor{Light: "#b45309", Dark: "#f5b453"}
	hue5    = lipgloss.AdaptiveColor{Light: "#be185d", Dark: "#f48fbf"}
	hue6    = lipgloss.AdaptiveColor{Light: "#c2410c", Dark: "#fb9a5b"}
	hue7    = lipgloss.AdaptiveColor{Light: "#4d7c0f", Dark: "#a3d95b"}
)

var hues = []lipgloss.AdaptiveColor{hue1, hue2, hue3, hue4, hue5, hue6, hue7}

var humanHue = lipgloss.AdaptiveColor{Light: "#334155", Dark: "#cbd5e1"}

var knownHues = map[string]lipgloss.AdaptiveColor{
	"coordinator": hue1, "implementer": hue2, "verifier": hue3, "explorer": hue4,
	"designer": hue5, "writer": hue6, "tester": hue7, "human": humanHue,
}

func groupHue(group string) lipgloss.AdaptiveColor {
	if group == "" {
		return cFg3
	}
	if h, ok := knownHues[group]; ok {
		return h
	}
	var x uint32
	for _, r := range group {
		x = x*31 + uint32(r)
	}
	return hues[(1+x%7)-1]
}

func tagColor(tag string) lipgloss.AdaptiveColor {
	switch tag {
	case "plan":
		return cAccent
	case "brief":
		return hue2
	case "result", "done":
		return cOk
	case "review":
		return hue1
	case "broadcast":
		return cWarn
	case "blocker":
		return cBad
	case "monitor":
		return hue3
	case "escalate":
		return hue6
	default:
		return cFg3
	}
}

func statusDot(status string) (string, lipgloss.AdaptiveColor) {
	switch status {
	case "working":
		return "●", cAccent
	case "waiting":
		return "○", cFg3
	case "done":
		return "●", cOk
	case "blocked":
		return "●", cWarn
	case "error":
		return "●", cBad
	default:
		return "○", cFg3
	}
}

var groupOrder = []string{"coordinator", "designer", "writer", "implementer", "verifier", "tester", "explorer"}

func groupRank(g string) int {
	for i, name := range groupOrder {
		if g == name {
			return i
		}
	}
	return len(groupOrder)
}

// orderedMembers returns roster members in canonical board order:
// role-group rank (coordinator first), then alpha by group, then instance_index.
func orderedMembers(roster *store.Roster) []store.Member {
	if roster == nil {
		return nil
	}
	members := append([]store.Member{}, roster.Members...)
	sort.SliceStable(members, func(i, j int) bool {
		ri, rj := groupRank(members[i].RoleGroup), groupRank(members[j].RoleGroup)
		if ri != rj {
			return ri < rj
		}
		if members[i].RoleGroup != members[j].RoleGroup {
			return members[i].RoleGroup < members[j].RoleGroup
		}
		if members[i].InstanceIndex != members[j].InstanceIndex {
			return members[i].InstanceIndex < members[j].InstanceIndex
		}
		return members[i].ID < members[j].ID
	})
	return members
}

type tickMsg time.Time

type deliveryDoneMsg struct {
	seq      int64
	target   string
	delivery router.DeliveryResult
	err      error
}

type focusDoneMsg struct{ err error }

type model struct {
	runDir    string
	runID     string
	plan      *store.Plan
	roster    *store.Roster
	server    *store.ServerInfo
	posts     []store.Post
	width     int
	height    int
	pane      int // 0 = roster, 1 = posts
	cursor    int
	postIdx   int
	expanded  map[int64]bool
	follow    bool
	filter    string // member filter
	graphView bool

	// modal
	modal     string // "", "broadcast", "direct"
	modalText string
	modalTo   string // target for modal

	err       string
	statusMsg string
}

func initialModel(runDir string) model {
	return model{
		runDir:   runDir,
		expanded: map[int64]bool{},
		follow:   true,
	}
}

func (m model) Init() tea.Cmd {
	return tea.Tick(400*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *model) reload() {
	if plan, err := store.LoadPlan(m.runDir); err == nil {
		m.plan = plan
		m.runID = plan.RunID
	}
	if roster, err := store.LoadRoster(m.runDir); err == nil {
		m.roster = roster
	}
	if posts, err := store.ReadPosts(m.runDir, store.ReadFilter{}); err == nil {
		m.posts = posts
	}
	if si, err := store.LoadServerInfo(m.runDir); err == nil {
		m.server = si
	} else {
		m.server = nil
	}
}

func (m model) visiblePosts() []store.Post {
	if m.filter == "" {
		return m.posts
	}
	out := []store.Post{}
	for _, p := range m.posts {
		if p.From == m.filter {
			out = append(out, p)
			continue
		}
		for _, t := range p.To {
			if store.NormalizeID(t) == m.filter {
				out = append(out, p)
				break
			}
		}
	}
	return out
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case deliveryDoneMsg:
		m.reload()
		if msg.err != nil {
			m.err = msg.err.Error()
			m.statusMsg = ""
		} else {
			m.err = ""
			if msg.delivery.Queued || msg.delivery.Status == "queued" {
				m.statusMsg = fmt.Sprintf("queued #%d → %s (%s)", msg.seq, msg.target, msg.delivery.Mode)
			} else if msg.delivery.Mode != "" && msg.delivery.Mode != "board_only" {
				m.statusMsg = fmt.Sprintf("sent #%d → %s (%s)", msg.seq, msg.target, msg.delivery.Mode)
			} else {
				m.statusMsg = fmt.Sprintf("posted #%d → %s", msg.seq, msg.target)
			}
			if msg.delivery.Error != "" {
				m.err = msg.delivery.Error
			}
		}
		return m, nil
	case focusDoneMsg:
		if msg.err != nil {
			m.err = msg.err.Error()
		} else {
			m.err = ""
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil
	case tickMsg:
		m.reload()
		return m, tea.Tick(400*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
	case tea.KeyMsg:
		if m.modal != "" {
			return m.updateModal(msg)
		}
		key := msg.String()
		switch key {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "tab":
			m.pane = (m.pane + 1) % 2
		case "j", "down":
			members := orderedMembers(m.roster)
			if m.pane == 0 && m.cursor < len(members)-1 {
				m.cursor++
			} else if m.pane == 1 {
				m.follow = false
				m.postIdx++
			}
		case "k", "up":
			if m.pane == 0 && m.cursor > 0 {
				m.cursor--
			} else if m.pane == 1 && m.postIdx > 0 {
				m.follow = false
				m.postIdx--
			}
		case "enter", " ":
			if m.pane == 0 {
				// toggle member filter from the roster pane
				members := orderedMembers(m.roster)
				if m.cursor < len(members) {
					id := members[m.cursor].ID
					if m.filter == id {
						m.filter = ""
					} else {
						m.filter = id
					}
				}
			} else {
				posts := m.visiblePosts()
				if len(posts) > 0 {
					idx := len(posts) - 1 - m.postIdx
					if idx >= 0 && idx < len(posts) {
						seq := posts[idx].Seq
						if m.expanded[seq] {
							delete(m.expanded, seq)
						} else {
							m.expanded[seq] = true
						}
					}
				}
			}
		case "g":
			m.graphView = !m.graphView
		case "f":
			m.follow = !m.follow
		case "p":
			members := orderedMembers(m.roster)
			if m.filter == "" && m.cursor < len(members) {
				m.filter = members[m.cursor].ID
			} else {
				m.filter = ""
			}
		case "esc":
			m.filter = ""
			m.graphView = false
		case "b":
			m.modal = "broadcast"
			m.modalText = ""
			m.modalTo = "all"
		case "m":
			members := orderedMembers(m.roster)
			if m.cursor < len(members) {
				m.modal = "direct"
				m.modalText = ""
				m.modalTo = members[m.cursor].ID
			}
		case "o":
			members := orderedMembers(m.roster)
			if m.cursor < len(members) {
				mem := members[m.cursor]
				m.statusMsg = "focusing…"
				return m, func() tea.Msg {
					return focusDoneMsg{err: router.RexFocus(mem.RexWindowID, mem.RexBlockID)}
				}
			}
		}
	}
	return m, nil
}

func (m model) updateModal(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.modal = ""
		m.modalText = ""
	case "tab", "ctrl+t":
		if m.modal == "broadcast" {
			if m.modalTo == "all" {
				m.modalTo = "coordinator"
			} else {
				m.modalTo = "all"
			}
		}
	case "enter":
		text := strings.TrimSpace(m.modalText)
		target := m.modalTo
		modalKind := m.modal
		m.modal = ""
		m.modalText = ""
		if text == "" {
			return m, nil
		}
		m.statusMsg = "sending…"
		m.err = ""
		runDir := m.runDir
		serverInfo := m.server
		return m, func() tea.Msg {
			tag := "note"
			if modalKind == "broadcast" {
				tag = "broadcast"
			}
			post, err := store.AppendPost(runDir, store.PostInput{
				From: "human", To: []string{target}, Tag: tag, Body: text,
			})
			if err != nil {
				return deliveryDoneMsg{target: target, err: err}
			}
			plan, _ := store.LoadPlan(runDir)
			rt, coord := "", ""
			if plan != nil {
				rt = plan.Runtime
				coord = plan.CoordThreadID
			}
			t3push := false
			if rt == "t3" {
				if serverInfo != nil {
					t3push = serverInfo.T3PushEnabled
				} else {
					t3push = envdetect.CanT3Push(coord)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 16*time.Second)
			delivery := router.DeliverViaDaemonOrDirect(ctx, runDir, post, rt, t3push, coord)
			cancel()
			return deliveryDoneMsg{seq: post.Seq, target: target, delivery: delivery}
		}
	case "backspace":
		if len(m.modalText) > 0 {
			r := []rune(m.modalText)
			m.modalText = string(r[:len(r)-1])
		}
	default:
		if len(msg.Runes) > 0 {
			m.modalText += string(msg.Runes)
		}
	}
	return m, nil
}

func (m model) View() string {
	if m.width == 0 {
		return "loading…"
	}
	var b strings.Builder
	wide := m.width >= 90

	// header
	title := "Swarm Board"
	if m.plan != nil && m.plan.Goal.Title != "" {
		title = m.plan.Goal.Title
	}
	counts := map[string]int{}
	for _, mem := range orderedMembers(m.roster) {
		counts[mem.Status]++
	}
	stat := fmt.Sprintf("  working:%d done:%d blocked:%d", counts["working"], counts["done"], counts["blocked"])
	srv := ""
	if m.server != nil {
		host := m.server.Host
		if host == "" {
			host = "127.0.0.1"
		}
		srv = fmt.Sprintf("  http://%s:%d", store.SanitizeTerminalInline(host), m.server.Port)
	}
	header := lipgloss.NewStyle().Bold(true).Foreground(cAccent).Render("▌ "+store.SanitizeTerminalInline(title)) +
		lipgloss.NewStyle().Foreground(cFg3).Render(store.SanitizeTerminalInline(fmt.Sprintf("  run %s  %s", m.runID, m.runtimeTag())+stat)+srv)
	b.WriteString(header + "\n")

	// sticky broadcast banner
	if bp := m.latestBroadcast(); bp != nil {
		banner := lipgloss.NewStyle().Foreground(cWarn).Render(
			fmt.Sprintf("▌ #%d @%s → @%s %s", bp.Seq, store.SanitizeTerminalInline(bp.From), store.SanitizeTerminalInline(strings.Join(bp.To, ",@")), truncateOneLine(store.SanitizeTerminalInline(bp.Body), m.width-20)))
		b.WriteString(banner + "\n")
	}

	bodyH := m.height - 6
	if bodyH < 3 {
		bodyH = 3
	}

	if m.graphView {
		b.WriteString(m.graphPane(bodyH))
	} else if wide {
		left := m.rosterPane(30, bodyH)
		right := m.postsPane(m.width-34, bodyH)
		b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, left, "  ", right))
	} else {
		b.WriteString(m.rosterPane(m.width, bodyH/2))
		b.WriteString(lipgloss.NewStyle().Foreground(cLine).Render(strings.Repeat("─", m.width)) + "\n")
		b.WriteString(m.postsPane(m.width, bodyH-bodyH/2))
	}

	// footer
	foot := m.footer()
	b.WriteString("\n" + foot)

	// modal overlay
	if m.modal != "" {
		label := "broadcast"
		if m.modal == "direct" {
			label = "message"
		}
		prompt := lipgloss.NewStyle().Foreground(cAccent).Bold(true).Render(
			fmt.Sprintf("[%s → @%s] (ctrl+t toggle target, enter send, esc cancel)", label, store.SanitizeTerminalInline(m.modalTo)))
		b.WriteString("\n" + prompt + "\n> " + store.SanitizeTerminalInline(m.modalText) + "█")
	}
	return b.String()
}

func (m model) runtimeTag() string {
	if m.plan != nil {
		return m.plan.Runtime
	}
	return ""
}

func (m model) latestBroadcast() *store.Post {
	for i := len(m.posts) - 1; i >= 0; i-- {
		if m.posts[i].Meta.Sticky {
			return &m.posts[i]
		}
	}
	return nil
}

func truncateOneLine(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if n < 4 {
		n = 4
	}
	r := []rune(s)
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func (m model) rosterPane(width, height int) string {
	var b strings.Builder
	hdr := lipgloss.NewStyle().Foreground(cFg3).Bold(true).Render("ROSTER")
	b.WriteString(hdr + "\n")
	members := orderedMembers(m.roster)
	if len(members) == 0 {
		return b.String()
	}
	// render in the same order orderedMembers produces, grouping contiguously
	idx := 0
	lines := 0
	lastGroup := ""
	for _, mem := range members {
		if lines >= height-1 {
			break
		}
		if mem.RoleGroup != lastGroup {
			lastGroup = mem.RoleGroup
			b.WriteString(lipgloss.NewStyle().Foreground(groupHue(lastGroup)).Bold(true).Render(store.SanitizeTerminalInline(lastGroup)) + "\n")
			lines++
			if lines >= height-1 {
				break
			}
		}
		dot, color := statusDot(mem.Status)
		line := fmt.Sprintf("  %s @%-14s %-9s r%d #%d", dot, store.SanitizeTerminalInline(mem.ID), store.SanitizeTerminalInline(mem.Agent), mem.Round, mem.LastSeq)
		if mem.Branch != "" {
			line += " ⎇ " + store.SanitizeTerminalInline(mem.Branch)
		}
		style := lipgloss.NewStyle().Foreground(color)
		if m.pane == 0 && idx == m.cursor {
			style = style.Bold(true).Background(lipgloss.AdaptiveColor{Light: "#f3f4f6", Dark: "#17191d"})
		}
		b.WriteString(style.Render(truncateOneLine(line, width)) + "\n")
		lines++
		idx++
	}
	return b.String()
}

func (m model) postsPane(width, height int) string {
	var b strings.Builder
	hdr := lipgloss.NewStyle().Foreground(cFg3).Bold(true).Render("POSTS")
	if m.filter != "" {
		hdr += lipgloss.NewStyle().Foreground(cWarn).Render("  filter:@" + store.SanitizeTerminalInline(m.filter))
	}
	b.WriteString(hdr + "\n")
	posts := m.visiblePosts()
	if len(posts) == 0 {
		b.WriteString(lipgloss.NewStyle().Foreground(cFg3).Render("  (no posts yet)") + "\n")
		return b.String()
	}
	if m.follow {
		m.postIdx = 0
	}
	// render newest-first
	type rendered struct {
		seq  int64
		text string
	}
	all := []rendered{}
	for i := len(posts) - 1; i >= 0; i-- {
		p := posts[i]
		tagStyle := lipgloss.NewStyle().Foreground(tagColor(p.Tag))
		targets := make([]string, len(p.To))
		for i, t := range p.To {
			targets[i] = store.SanitizeTerminalInline(t)
		}
		first := fmt.Sprintf("#%-4d %-9s @%s → @%s  %s",
			p.Seq, tagStyle.Render(store.SanitizeTerminalInline(p.Tag)), store.SanitizeTerminalInline(p.From), strings.Join(targets, ",@"), shortTime(p.Ts))
		body := truncateOneLine(store.SanitizeTerminalInline(p.Body), width-4)
		text := first + "\n  " + body
		if m.expanded[p.Seq] {
			text = first + "\n" + indentWrap(store.SanitizeTerminal(p.Body), width-4)
		}
		all = append(all, rendered{p.Seq, text})
	}
	if m.postIdx >= len(all) {
		m.postIdx = len(all) - 1
	}
	if m.postIdx < 0 {
		m.postIdx = 0
	}
	lines := 0
	for i := m.postIdx; i < len(all) && lines < height-1; i++ {
		nl := strings.Count(all[i].text, "\n") + 1
		text := all[i].text
		if m.pane == 1 && i == m.postIdx {
			text = lipgloss.NewStyle().Background(lipgloss.AdaptiveColor{Light: "#f3f4f6", Dark: "#17191d"}).Render(text)
		}
		b.WriteString(text + "\n")
		lines += nl
	}
	return b.String()
}

func shortTime(ts string) string {
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		return t.Local().Format("15:04:05")
	}
	return ts
}

func indentWrap(s string, width int) string {
	if width < 10 {
		width = 10
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			out = append(out, "  ")
			continue
		}
		line := "  "
		for _, w := range words {
			if len(line)+len(w)+1 > width {
				out = append(out, line)
				line = "  " + w
			} else if line == "  " {
				line += w
			} else {
				line += " " + w
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func (m model) graphPane(height int) string {
	var b strings.Builder
	b.WriteString(lipgloss.NewStyle().Foreground(cFg3).Bold(true).Render("GRAPH") + "\n")
	if m.roster == nil {
		return b.String()
	}
	g := store.BuildGraph(m.roster, m.posts)
	for _, n := range g.Nodes {
		dot, color := statusDot(n.Status)
		line := fmt.Sprintf("  %s @%s (%s)", dot, store.SanitizeTerminalInline(n.ID), store.SanitizeTerminalInline(n.RoleGroup))
		if n.Broadcasts > 0 {
			line += fmt.Sprintf("  bcast:%d", n.Broadcasts)
		}
		b.WriteString(lipgloss.NewStyle().Foreground(color).Render(line) + "\n")
	}
	if len(g.Edges) > 0 {
		b.WriteString(lipgloss.NewStyle().Foreground(cFg3).Render("  edges:") + "\n")
		for _, e := range g.Edges {
			mark := ""
			if e.Broadcast {
				mark = " ⚡"
			}
			b.WriteString(fmt.Sprintf("    @%s → @%s ×%d%s\n", store.SanitizeTerminalInline(e.From), store.SanitizeTerminalInline(e.To), e.Count, mark))
		}
	}
	return b.String()
}

func (m model) footer() string {
	parts := []string{"tab pane", "j/k nav", "enter expand", "b broadcast", "m msg", "g graph", "o rex-focus", "f follow", "p filter", "q quit"}
	if m.err != "" {
		parts = append([]string{lipgloss.NewStyle().Foreground(cBad).Render("err: " + store.SanitizeTerminalInline(m.err))}, parts...)
	}
	followTag := "follow:off"
	if m.follow {
		followTag = "follow:on"
	}
	parts = append([]string{followTag}, parts...)
	if m.statusMsg != "" {
		parts = append([]string{store.SanitizeTerminalInline(m.statusMsg)}, parts...)
	}
	return lipgloss.NewStyle().Foreground(cFg3).Render(strings.Join(parts, "  ·  "))
}

// Run launches the TUI board.
func Run(runDir string) error {
	m := initialModel(runDir)
	m.reload()
	p := tea.NewProgram(m, tea.WithAltScreen())
	_, err := p.Run()
	return err
}
