package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	mint   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#206658", Dark: "#96CDBB"})
	iris   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#42525B", Dark: "#C2CDCF"})
	low    = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#536271", Dark: "#98A5B5"})
	alert  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#9B4B0E", Dark: "#F8BD82"})
	chatOn = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#194A3D", Dark: "#CCE8DE"}).Background(lipgloss.AdaptiveColor{Light: "#D6E8DF", Dark: "#30423C"})
	rule   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#B0B9BE", Dark: "#45545D"})
	bold   = lipgloss.NewStyle().Bold(true)
)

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

func (e *entry) rows(width int, expanded bool) []string {
	if e.cacheLines != nil && e.cacheWidth == width && e.cacheExpanded == expanded {
		return e.cacheLines
	}
	var rows []string
	if e.Role == "tool" || e.Role == "thought" {
		title, details, _ := strings.Cut(e.Text, "\n")
		mark := "·"
		style := low
		switch e.status {
		case "running", "in_progress", "pending":
			mark = "›"
			style = mint
		case "completed", "finished":
			mark = "✓"
		case "deferred":
			mark = "↺"
			title += " · waiting for project rules"
		case "failed", "cancelled":
			mark = "!"
			style = alert
		}
		if e.Role == "thought" {
			title = "Thinking"
			details = e.Text
		}
		title = line(title)
		if title == "" {
			title = "Tool"
		}
		row := "  " + style.Render(mark) + " " + low.Render(title)
		switch e.reviewStatus {
		case "checking":
			row += mint.Render(" · reviewing")
		case "held", "cached":
			row += alert.Render(" · held by review")
		case "unavailable":
			row += alert.Render(" · reviewer unavailable")
		}
		rows = []string{crop(row, width)}
		if expanded && details != "" {
			for _, s := range strings.Split(ansi.Wrap(plain(details), max(1, width-8), ""), "\n") {
				rows = append(rows, "     "+rule.Render("│ ")+s)
			}
		}
		e.cacheWidth, e.cacheExpanded, e.cacheLines = width, expanded, rows
		return rows
	}
	// Prompts keep their left edge after sending. Assistant prose gets the
	// same width and alignment as the code blocks it contains.
	if e.Role == "assistant" || e.Role == "text" {
		for _, s := range markdownRows(e.Text, max(1, width-4)) {
			rows = append(rows, "  "+s)
		}
	} else {
		prefix := "  "
		style := low
		switch e.Role {
		case "user":
			prefix = "  " + low.Render("┃ ")
			style = bold
		case "error":
			prefix = "  " + alert.Render("! ")
			style = alert
		}
		for _, s := range strings.Split(ansi.Wrap(plain(e.Text), max(1, width-ansi.StringWidth(prefix)-1), ""), "\n") {
			rows = append(rows, prefix+style.Render(s))
		}
	}
	rows = append(rows, "")
	e.cacheWidth, e.cacheExpanded, e.cacheLines = width, expanded, rows
	return rows
}

// Only traverse the visible end of the transcript unless the user scrolls.
func history(t *thread, width, height int) []string {
	if height <= 0 {
		return nil
	}
	type block struct{ lines []string }
	blocks := make([]block, 0, 8)
	count := 0
	for i := len(t.entries) - 1; i >= 0 && count < t.scroll+height; i-- {
		r := t.entries[i].rows(width, t.expanded)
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
	return renderEditor(e, width, maxLines, "▏")
}
func renderEditor(e editor, width, maxLines int, caret string) []string {
	w := max(1, width-4)
	before := string(e.text[:e.pos])
	after := string(e.text[e.pos:])
	lines := strings.Split(ansi.Hardwrap(before+caret+after, w, true), "\n")
	cursorRow := strings.Count(ansi.Hardwrap(before+"▏", w, true), "\n")
	start := max(0, min(max(0, len(lines)-maxLines), cursorRow-maxLines+1))
	return lines[start:min(len(lines), start+maxLines)]
}

func (m *Model) footer(c *Chat, t *thread) []string {
	if t == nil {
		return []string{low.Render(" Ctrl+O workspace   Ctrl+T chat   Ctrl+G keys")}
	}
	if t.question != nil {
		return m.questionRows(t.question)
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
	rows := []string{}
	if t.busy {
		rows = append(rows, "  "+mint.Render(t.work.indicator())+" "+low.Render(crop(line(t.work.label()), max(1, m.width-7))))
	}
	if n := len(t.steering); n > 0 {
		d := t.steering[0]
		label := fmt.Sprintf("  ↳ Queued (%d) · ", n) + line(string(d.editor.text))
		if len(d.pics) > 0 {
			label += fmt.Sprintf(" [%d image(s)]", len(d.pics))
		}
		rows = append(rows, iris.Render(crop(label, m.width)))
	}
	caret := "▏"
	if m.caretHidden || m.nav.focus {
		caret = " "
	}
	for _, s := range renderEditor(t.draft, m.width-2, min(4, max(1, m.height/6)), caret) {
		if len(t.draft.text) == 0 && len(t.pics) == 0 {
			if t.promptActive && m.act.Steer != nil {
				s += " Add a follow-up…"
			} else {
				s += " Message Δf…"
			}
		}
		rows = append(rows, "  "+mint.Bold(true).Render("┃")+promptFill.Render(fill(" "+s, max(1, m.width-5))))
	}
	if t.reading > 0 {
		rows = append(rows, low.Render("   Reading attachment…"))
	}
	if len(t.pics) > 0 {
		names := make([]string, 0, len(t.pics))
		for _, p := range t.pics {
			names = append(names, "▧ "+line(p.Name))
		}
		rows = append(rows, "    "+low.Render(fmt.Sprintf("(%d) ", len(names))+strings.Join(names, " · ")))
	}
	if t.status != "" {
		rows = append(rows, alert.Render(" ! "+line(t.status)))
	}
	if len(t.waiting) > 0 {
		rows = append(rows, alert.Render(" Earlier draft available · Ctrl+R to switch"))
	}
	hints := m.commandHints(t, min(5, max(0, m.height-10)))
	rows = append(rows, hints...)
	return rows
}

func (m *Model) panel() []string {
	d := m.dialog
	if strings.HasPrefix(d.kind, "skill-") {
		return m.skillsPanel()
	}
	if strings.HasPrefix(d.kind, "mcp-") {
		return m.mcpPanel()
	}
	switch d.kind {
	case "tool-log":
		return m.toolLogPanel()
	case "history":
		return m.historyPanel()
	case "commands", "config-choice", "cmd-output", "cmd-wait":
		return m.commandPanel()
	case "keys":
		return []string{
			mint.Bold(true).Render(" Keyboard"),
			"",
			" F3 / Ctrl+N      Focus or leave the workspace list",
			" ↑↓ / Enter       Browse the list / open a chat",
			" ← / →            Collapse or expand a workspace",
			" Delete           Delete the highlighted chat",
			" Ctrl+O           Open workspace folder",
			" Ctrl+B / Alt+←→  Switch workspace",
			" Ctrl+T           New chat and provider",
			" Ctrl+Y           Find a saved conversation",
			" F7 / Ctrl+D      Inspect tool inputs and results",
			" Ctrl+K           Close chat or workspace tab",
			" Tab / Shift+Tab  Switch chat",
			" Ctrl+L           Sign in to a provider",
			"",
			" Enter            Send, or steer the current turn",
			" Ctrl+J           Add a line to the message",
			" Mouse drag       Select text, then Ctrl+C to copy",
			" F8               Choose text to copy from chat",
			" F4 / Ctrl+P      Paste screenshot, files or text",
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
		capacity := max(1, m.height-10)
		start := max(0, d.pick-capacity+1)
		for i := start; i < min(start+capacity, len(d.providers)); i++ {
			name := line(d.providers[i].Name)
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
		if m.status != "" {
			rows = append(rows, alert.Render(" ! "+line(m.status)))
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
			rows = append(rows, "", " Saved chats stay in history.")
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
		return []string{alert.Bold(true).Render(" Quit Δf?"), "", " This closes live connections and discards unsent drafts.", "", low.Render(" Y quit   N or Esc back")}
	default:
		return []string{low.Render(" Opening…")}
	}
}

var promptFill = lipgloss.NewStyle().Background(lipgloss.AdaptiveColor{Light: "#EBF2EF", Dark: "#202927"})

func (m *Model) settingLine(c *Chat, width int) (string, int, int) {
	model, effort := m.modelLabels(c)
	// Reserve room for effort even when the model ID is long.
	modelPrefix, effortPrefix := "Model ", "Effort "
	if width < 46 {
		modelPrefix = ""
		effortPrefix = ""
	}
	effort = crop(line(effort), max(3, min(15, width/3)))
	right := low.Render(effortPrefix) + iris.Render(effort)
	model = crop(line(model), max(1, width-ansi.StringWidth(right)-len(modelPrefix)-7))
	left := "  " + low.Render(modelPrefix) + iris.Render(model)
	split := ansi.StringWidth(left) + 3
	row := left + rule.Render("  ·  ") + right
	return row, split, ansi.StringWidth(row)
}

func activeStatus(t *thread, showActivity bool) string {
	if t == nil {
		return ""
	}
	switch {
	case t.openState == "viewing":
		return "◇ viewing snapshot"
	case t.openState == "unavailable":
		return "◇ unavailable"
	case t.question != nil:
		return "◇ question"
	case len(t.pending) > 0:
		return "◈ approval"
	case t.loading:
		return "◌ opening"
	case t.reading > 0:
		return "◌ attaching"
	case t.busy:
		if showActivity {
			// The inline activity row names the operation and shows elapsed time.
			return ""
		}
		return "● working"
	case t.scroll > 0:
		return fmt.Sprintf("↑ %d lines", t.scroll)
	default:
		return "○ ready"
	}
}

func (m *Model) composer(c *Chat, t *thread) []string {
	footer := m.footer(c, t)
	if m.status != "" {
		footer = append([]string{alert.Render(" ! " + line(m.status))}, footer...)
	}
	return footer
}

func (m *Model) paneRows(compact bool) []string {
	w := m.workspace()
	c := activeChat(w)
	var t *thread
	name := "Workspace"
	if w != nil {
		name = workName(w.Path)
	}
	if c != nil {
		t = m.threads[c.ID]
		name = c.Title
		if strings.TrimSpace(name) == "" {
			name = "New chat"
		}
	}
	status := activeStatus(t, m.dialog.kind == "")
	statusStyle := low
	if t != nil && len(t.pending) > 0 {
		statusStyle = alert
	} else if t != nil && t.busy {
		statusStyle = mint
	}
	var trailer string
	if status != "" {
		trailer = statusStyle.Render(status)
	}
	if t != nil && m.width >= 48 {
		var mode string
		switch t.mode {
		case "auto":
			mode = "Auto review"
		case "ask":
			mode = "Ask me"
		case "read-only":
			mode = "Read only"
		}
		if mode != "" {
			if trailer != "" {
				trailer = low.Render(" · ") + trailer
			}
			trailer = low.Render(mode) + trailer
		}
	}
	if trailer != "" {
		trailer += "  "
	}
	lead := "  "
	if compact {
		lead = mint.Bold(true).Render(" ☰  ")
	}
	header := lead + bold.Render(crop(line(name), max(1, m.width-ansi.StringWidth(trailer)-ansi.StringWidth(lead)-1)))
	rows := []string{padBetween(header, trailer, m.width)}
	if c != nil {
		settings, _, _ := m.settingLine(c, m.width)
		rows = append(rows, settings)
	} else {
		rows = append(rows, "")
	}
	rows = append(rows, rule.Render(strings.Repeat("─", m.width)))
	available := m.height - len(rows) - 1
	if m.dialog.kind != "" {
		panel := m.panel()
		if len(panel) > 0 {
			last := len(panel) - 1
			if ansi.StringWidth(panel[last]) > m.width {
				panel = append(panel[:last], strings.Split(ansi.Wrap(panel[last], m.width, ""), "\n")...)
			}
		}
		if len(panel) > available && m.dialog.kind == "keys" {
			n := max(1, available-2)
			content := panel[1 : len(panel)-1]
			m.dialog.scroll = min(m.dialog.scroll, max(0, len(content)-n))
			part := append([]string{panel[0]}, content[m.dialog.scroll:m.dialog.scroll+n]...)
			panel = append(part, low.Render(" Esc back   PgUp/PgDn scroll"))
		} else if len(panel) > available {
			panel = append(panel[:max(0, available-1)], panel[len(panel)-1])
		}
		rows = append(rows, panel...)
	} else {
		footer := m.composer(c, t)
		if t != nil {
			height := max(0, available-len(footer))
			if m.selection != nil && m.selection.id == c.ID {
				rows = append(rows, m.selection.visible(height)...)
			} else {
				rows = append(rows, history(t, m.width, height)...)
			}
		}
		rows = append(rows, footer...)
	}
	for len(rows) < m.height-1 {
		rows = append(rows, "")
	}
	hints, _ := m.chatShortcuts(t, m.width)
	if m.selection != nil {
		hints = "  Ctrl+C copy selection   Esc clear"
	} else if m.dialog.kind != "" {
		hints = ""
		if len(rows) > 0 {
			found := false
			for _, r := range rows {
				if strings.Contains(ansi.Strip(crop(r, m.width)), "Esc ") {
					found = true
					break
				}
			}
			if !found && m.dialog.kind != "working" {
				hints = "  Esc back"
			}
		}
	} else if m.nav.focus {
		hints = "  ↑↓ browse   Enter open   Del delete   Esc write"
	}
	rows = append(rows[:min(len(rows), m.height-1)], low.Render(crop(hints, m.width)))
	return rows
}

func (m *Model) View() string {
	if m.width < 22 || m.height < 8 {
		return crop("Δf · resize terminal", m.width)
	}
	railWidth := m.railWidth()
	if railWidth == m.width {
		return strings.Join(m.sidebarRows(railWidth), "\n")
	}
	// Every panel wraps to the transcript column; the physical viewport is
	// kept intact for hit testing, window resizing and scroll anchoring.
	pane := *m

	pane.width = m.chatWidth()
	rows := pane.paneRows(m.width < splitAt)
	m.dialog.scroll = pane.dialog.scroll
	var rail []string
	if railWidth > 0 {
		rail = m.sidebarRows(railWidth)
	}
	for i, row := range rows {
		rows[i] = crop(row, pane.width)
		if railWidth > 0 {
			junction := "│"
			switch i {
			case 2:
				junction = "┼"
			case m.height - 3:
				junction = "┤"
			}
			rows[i] = rail[i] + rule.Render(junction) + rows[i]
		}
	}
	return strings.Join(rows, "\n")
}
