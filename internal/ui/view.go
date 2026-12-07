package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	mint   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#08675B", Dark: "#87DDC7"})
	iris   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#6A4490", Dark: "#C0A2EF"})
	low    = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#536271", Dark: "#98A5B5"})
	alert  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#9B4B0E", Dark: "#F8BD82"})
	on     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#182825")).Background(lipgloss.Color("#8FDCC3"))
	chatOn = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#271F32")).Background(lipgloss.Color("#C4A8EC"))
	bold   = lipgloss.NewStyle().Bold(true)
)

type hit struct {
	row, x, end, workspace, chat int
	action                       string
}
type tab struct {
	name            string
	workspace, chat int
}

func crop(s string, n int) string {
	if n <= 0 {
		return ""
	}
	return ansi.Truncate(s, n, "…")
}
func padBetween(a, b string, width int) string {
	space := width - lipgloss.Width(a) - lipgloss.Width(b)
	if space < 1 {
		return crop(a, width)
	}
	return a + strings.Repeat(" ", space) + b
}

func (m *Model) strip(row int, label string, items []tab, selected int, style lipgloss.Style, add string) (string, []hit) {
	left := low.Render(label) + " "
	end := low.Render(" + ")
	budget := m.width - lipgloss.Width(left) - lipgloss.Width(end)
	if budget < 3 {
		return crop(left+end, m.width), nil
	}
	// Fit neighbours around the active tab first, then fill leftover space.
	tabs := make([]string, len(items))
	for i, it := range items {
		tabs[i] = " " + crop(line(it.name), max(1, min(20, budget-2))) + " "
	}
	lo, hi := max(0, selected), max(0, selected)
	if len(items) > 0 {
		used := lipgloss.Width(tabs[lo])
		for {
			grew := false
			if hi+1 < len(items) && used+lipgloss.Width(tabs[hi+1])+1 <= budget {
				hi++
				used += lipgloss.Width(tabs[hi]) + 1
				grew = true
			}
			if lo > 0 && used+lipgloss.Width(tabs[lo-1])+1 <= budget {
				lo--
				used += lipgloss.Width(tabs[lo]) + 1
				grew = true
			}
			if !grew {
				break
			}
		}
	}
	out := left
	var hits []hit
	for i := lo; i <= hi && i < len(items); i++ {
		if i > lo {
			out += " "
		}
		x := lipgloss.Width(out)
		text := tabs[i]
		if i == selected {
			// A marker keeps active tabs readable with NO_COLOR or plain output.
			text = style.Render("›" + strings.TrimPrefix(text, " "))
		} else {
			text = low.Render(text)
		}
		out += text
		hits = append(hits, hit{row, x, lipgloss.Width(out), items[i].workspace, items[i].chat, ""})
	}
	x := lipgloss.Width(out)
	out += end
	hits = append(hits, hit{row, x, lipgloss.Width(out), -1, -1, add})
	return out, hits
}

func (m *Model) header() (string, string, []hit) {
	var ws, cs []tab
	wi, ci := 0, 0
	for i, w := range m.state.Workspaces {
		ws = append(ws, tab{workName(w.Path), i, -1})
		if w.ID != m.state.ActiveWorkspace {
			continue
		}
		wi = i
		for j, c := range w.Chats {
			name := c.Title
			if strings.TrimSpace(name) == "" || name == "New chat" {
				name = "New chat · " + c.Provider
			}
			t := m.threads[c.ID]
			if t != nil && len(t.pending) > 0 {
				name = "! " + name
			} else if t != nil && t.busy {
				name = "* " + name
			}
			cs = append(cs, tab{name, i, j})
			if c.ID == w.ActiveChat {
				ci = j
			}
		}
	}
	wbar, wh := m.strip(1, "work", ws, wi, on, "workspace")
	action := "provider"
	if len(ws) == 0 {
		action = "workspace"
	}
	cbar, ch := m.strip(2, "chat", cs, ci, chatOn, action)
	return wbar, cbar, append(wh, ch...)
}

func (e *entry) rows(width int, provider string) []string {
	if e.cacheLines != nil && e.cacheWidth == width {
		return e.cacheLines
	}
	text := plain(e.Text)
	var name string
	var style lipgloss.Style
	switch e.Role {
	case "user":
		name = "you"
		style = mint
	case "assistant", "text":
		name = "fx · " + line(provider)
		style = iris
	case "thought":
		name = "thinking"
		style = low
	case "tool":
		name = "tool"
		if e.status != "" {
			name += " · " + line(e.status)
		}
		style = low
	case "error":
		name = "error"
		style = alert
	default:
		name = "fx"
		style = low
	}
	rows := []string{style.Bold(true).Render(" " + name)}
	for _, s := range strings.Split(ansi.Wrap(text, max(1, width-3), ""), "\n") {
		if e.Role == "thought" || e.Role == "tool" || e.Role == "notice" {
			s = low.Render(s)
		}
		rows = append(rows, "   "+s)
	}
	rows = append(rows, "")
	e.cacheWidth, e.cacheLines = width, rows
	return rows
}

// Only traverse the visible end of the transcript unless the user scrolls.
func history(t *thread, width, height int, provider string) []string {
	if height <= 0 {
		return nil
	}
	type block struct{ lines []string }
	blocks := make([]block, 0, 8)
	count := 0
	for i := len(t.entries) - 1; i >= 0 && count < t.scroll+height; i-- {
		r := t.entries[i].rows(width, provider)
		blocks = append(blocks, block{r})
		count += len(r)
	}
	t.scroll = min(t.scroll, max(0, count-height))
	skip := max(0, count-height-t.scroll)
	out := make([]string, 0, height)
	for i := len(blocks) - 1; i >= 0; i-- {
		rows := blocks[i].lines
		if skip >= len(rows) {
			skip -= len(rows)
			continue
		}
		rows = rows[skip:]
		skip = 0
		n := min(len(rows), height-len(out))
		out = append(out, rows[:n]...)
	}
	return out
}

func editLines(e editor, width, maxLines int) []string {
	w := max(1, width-4)
	before := string(e.text[:e.pos])
	after := string(e.text[e.pos:])
	lines := strings.Split(ansi.Hardwrap(before+"▏"+after, w, true), "\n")
	cursorRow := strings.Count(ansi.Hardwrap(before+"▏", w, true), "\n")
	start := max(0, min(max(0, len(lines)-maxLines), cursorRow-maxLines+1))
	return lines[start:min(len(lines), start+maxLines)]
}

func (m *Model) footer(c *Chat, t *thread) []string {
	if t == nil {
		return []string{low.Render(" Ctrl+O workspace   Ctrl+T chat   Ctrl+G keys")}
	}
	if len(t.pending) > 0 {
		req := t.pending[0]
		rows := []string{alert.Bold(true).Render(" Permission requested")}
		prompt := strings.Split(ansi.Wrap(plain(req.Text), max(1, m.width-4), ""), "\n")
		page := max(1, m.height/4)
		t.details = min(t.details, max(0, len(prompt)-page))
		if len(prompt) > page {
			rows[0] += low.Render(fmt.Sprintf("   %d–%d of %d · PgUp/PgDn", t.details+1, min(len(prompt), t.details+page), len(prompt)))
		}
		for _, p := range prompt[t.details:min(len(prompt), t.details+page)] {
			rows = append(rows, "   "+p)
		}
		for i, opt := range req.Options {
			label := "   " + line(opt.Name)
			if i == t.option {
				label = alert.Bold(true).Render(" › " + line(opt.Name))
			}
			rows = append(rows, label)
		}
		if t.status != "" {
			rows = append(rows, alert.Render(" ! "+line(t.status)))
		}
		return append(rows, low.Render(" ↑↓ choose   Enter confirm   Esc stop turn"))
	}
	state := "ready"
	if t.loading {
		state = "opening saved chat…"
	}
	if t.busy {
		state = "working · Esc to stop"
	}
	if t.reading > 0 {
		state = "reading clipboard or file…"
	}
	if t.scroll > 0 {
		state = fmt.Sprintf("↑ %d lines · Ctrl+End for latest", t.scroll)
	}
	rows := []string{padBetween(mint.Render(" ╭─ ")+bold.Render(line(c.Provider)), low.Render(state+" "), m.width)}
	for _, s := range editLines(t.draft, m.width, min(4, max(1, m.height/6))) {
		rows = append(rows, mint.Render(" │ ")+s)
	}
	if len(t.pics) > 0 {
		names := make([]string, 0, len(t.pics))
		for _, p := range t.pics {
			names = append(names, "▧ "+line(p.Name))
		}
		rows = append(rows, mint.Render(" │ ")+iris.Render(fmt.Sprintf("(%d) ", len(names))+strings.Join(names, " · ")))
	}
	if t.status != "" {
		rows = append(rows, alert.Render(" ! "+line(t.status)))
	}
	if len(t.waiting) > 0 {
		rows = append(rows, alert.Render(" Earlier draft available · Ctrl+R to switch"))
	}
	if m.width < 68 {
		rows = append(rows, low.Render(" ^G keys   Enter send   ^P paste   ^F file"))
	} else {
		rows = append(rows, low.Render(" Enter send   Ctrl+P paste   Ctrl+F file   Ctrl+T chat   Ctrl+G keys"))
	}
	return rows
}

func (m *Model) panel() []string {
	d := m.dialog
	switch d.kind {
	case "keys":
		return []string{
			mint.Bold(true).Render(" Keyboard"),
			"",
			" Ctrl+O           Open workspace folder",
			" Ctrl+B / Alt+←→  Switch workspace",
			" Ctrl+T           New chat and provider",
			" Ctrl+K           Close chat or workspace tab",
			" Tab / Shift+Tab  Switch chat",
			" Ctrl+L           Sign in to a provider",
			"",
			" Enter            Send message and attachments",
			" Ctrl+J           Add a line to the message",
			" Ctrl+P / Ctrl+V  Paste screenshot, files or text",
			" Ctrl+F           Attach an image by path",
			" Ctrl+X           Remove the last attachment",
			" PgUp / PgDn      Scroll chat",
			" Esc              Cancel the active turn",
			" Ctrl+Q           Quit",
			"", low.Render(" Esc back"),
		}
	case "provider", "login":
		title := " New chat"
		if d.kind == "login" {
			title = " Sign in"
		}
		rows := []string{mint.Bold(true).Render(title), ""}
		for i, name := range []string{"Claude Code", "Codex"} {
			if i == d.pick {
				rows = append(rows, chatOn.Render(" › "+name+" "))
			} else {
				rows = append(rows, "   "+name)
			}
		}
		hint := " ↑↓ select   Enter start   L sign in   Esc back"
		if d.kind == "login" {
			hint = " ↑↓ select   Enter sign in   Esc back"
		}
		return append(rows, "", low.Render(hint))
	case "workspace", "file":
		title, hint := " Open workspace", " Folder path · Enter open · Esc back"
		if d.kind == "file" {
			title, hint = " Attach images", " Paths, one per line · Enter attach · Esc back"
		}
		rows := []string{mint.Bold(true).Render(title), ""}
		for _, s := range editLines(d.input, m.width, 4) {
			rows = append(rows, " › "+s)
		}
		if m.status != "" {
			rows = append(rows, alert.Render(" ! "+line(m.status)))
		}
		return append(rows, "", low.Render(hint))
	case "close", "close-confirm":
		w := m.workspace()
		if w == nil {
			return nil
		}
		labels := []string{"", "Workspace · " + line(w.Path)}
		if c := activeChat(w); c != nil {
			labels[0] = "Chat · " + line(c.Title)
		}
		if d.kind == "close-confirm" {
			rows := []string{alert.Bold(true).Render(" Close this tab?"), "", "   " + labels[d.pick]}
			rows = append(rows, "", " Saved chats stay in FX.")
			rows = append(rows, strings.Split(ansi.Wrap(" Unsent drafts in closed tabs are discarded.", m.width, ""), "\n")...)
			return append(rows, "", low.Render(" Y close   N or Esc back"))
		}
		rows := []string{mint.Bold(true).Render(" Close tab"), ""}
		for i, label := range labels {
			if label == "" {
				continue
			}
			if i == d.pick {
				rows = append(rows, chatOn.Render(" › "+label+" "))
			} else {
				rows = append(rows, "   "+label)
			}
		}
		return append(rows, "", low.Render(" ↑↓ choose   Enter continue   Esc back"))
	case "quit":
		return []string{alert.Bold(true).Render(" Quit FX Nook?"), "", " This closes live connections and discards unsent drafts.", "", low.Render(" Y quit   N or Esc back")}
	default:
		return []string{low.Render(" Opening…")}
	}
}

func (m *Model) View() string {
	if m.width < 22 || m.height < 8 {
		return crop("fx/nook · resize terminal", m.width)
	}
	w := m.workspace()
	c := activeChat(w)
	head := mint.Bold(true).Render(" fx/nook")
	if w != nil && m.width > 50 {
		head += low.Render("   " + crop(line(w.Path), m.width-30))
	}
	rows := []string{padBetween(head, low.Render("=^.^= "), m.width)}
	wbar, cbar, _ := m.header()
	rows = append(rows, wbar, cbar)
	rows = append(rows, low.Render(strings.Repeat("─", m.width)))
	if m.dialog.kind != "" {
		panel := m.panel()
		available := m.height - len(rows)
		if len(panel) > available && m.dialog.kind == "keys" {
			// Keep the panel title and navigation visible on short terminals.
			n := max(1, available-2)
			content := panel[1 : len(panel)-1]
			m.dialog.scroll = min(m.dialog.scroll, max(0, len(content)-n))
			part := append([]string{panel[0]}, content[m.dialog.scroll:m.dialog.scroll+n]...)
			panel = append(part, low.Render(" Esc back   PgUp/PgDn scroll"))
		} else if len(panel) > available {
			// Preserve the exit key even in a short terminal.
			panel = append(panel[:max(0, m.height-len(rows)-1)], panel[len(panel)-1])
		}
		rows = append(rows, panel...)
	} else {
		var t *thread
		if c != nil {
			t = m.threads[c.ID]
		}
		footer := m.footer(c, t)
		if m.status != "" {
			footer = append([]string{alert.Render(" ! " + line(m.status))}, footer...)
		}
		bodyHeight := max(0, m.height-len(rows)-len(footer))
		var body []string
		if t != nil && len(t.entries) > 0 {
			body = history(t, m.width, bodyHeight, c.Provider)
		} else if bodyHeight > 1 {
			hint := "Ctrl+O  Open a workspace"
			if w != nil {
				hint = "Ctrl+T  Start a chat"
			}
			if c != nil {
				hint = "Write a message below"
			}
			body = append(body, "", low.Render("   "+hint))
		}
		rows = append(rows, body...)
		for len(rows) < m.height-len(footer) {
			rows = append(rows, "")
		}
		rows = append(rows, footer...)
	}
	for i := range rows {
		rows[i] = crop(rows[i], m.width)
	}
	return strings.Join(rows[:min(len(rows), m.height)], "\n")
}
