package ui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	mint   = lipgloss.NewStyle()
	iris   = lipgloss.NewStyle()
	low    = lipgloss.NewStyle().Faint(true)
	alert  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "130", Dark: "180"})
	chatOn = lipgloss.NewStyle().Bold(true)
	rule   = lipgloss.NewStyle().Faint(true)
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

func (e *entry) rows(width int) []string {
	if e.cacheLines != nil && e.cacheWidth == width {
		return e.cacheLines
	}
	var rows []string
	e.cacheDocumentSpans = nil
	if e.Role == "tool" || e.Role == "thought" {
		title, details, _ := strings.Cut(e.Text, "\n")
		mark := "·"
		style := low
		switch e.status {
		case "running", "in_progress", "pending":
			mark = uiLabel("◌")
			style = mint
		case "completed", "finished":
			mark = uiLabel("✓")
		case "deferred":
			mark = uiLabel("↺")
			title += " · waiting for project rules"
		case "failed":
			mark = uiLabel("×")
			style = failure
		case "cancelled":
			mark = uiLabel("–")
		}
		if e.Role == "thought" {
			title = "Thinking"
		}
		if editorial && e.groupable() {
			var args struct{ Path, Command string }
			if json.Unmarshal([]byte(e.input), &args) == nil {
				switch e.toolName {
				case "read_file":
					if args.Path != "" {
						title = "read " + args.Path
					}
				case "shell", "run_command":
					if args.Command != "" {
						title = args.Command
					}
				}
			}
			title += toolDuration([]entry{*e})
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
		if e.status == "failed" || e.status == "cancelled" {
			reason := e.status
			if first, _, _ := strings.Cut(strings.TrimSpace(plain(details)), "\n"); first != "" {
				reason += " · " + first
			}
			rows = append(rows, crop("    "+style.Render(reason), width))
		}
		e.cacheWidth, e.cacheLines = width, rows
		return rows
	}
	if e.Role == "assistant" || e.Role == "text" {
		var links documentLinks
		body := links.rows(e.Text, max(1, width-4))
		if len(links) != 0 {
			e.cacheDocumentSpans = make([][]documentSpan, len(body))
		}
		for i, s := range body {
			row := "  " + s
			if len(links) != 0 {
				row, e.cacheDocumentSpans[i] = links.extract(row)
			}
			rows = append(rows, row)
		}
	} else {
		prefix := "  "
		style := low
		switch e.Role {
		case "user":
			prefix = "  " + userStyle(accent).Render(uiLabel("›")) + " "
			style = userStyle(bold)
			if editorial {
				style = userStyle(lipgloss.NewStyle())
			}
		case "error":
			prefix = "  " + failure.Render(uiLabel("×")) + " "
			style = failure
		}
		for _, s := range strings.Split(ansi.Wrap(plain(e.Text), max(1, min(92, width-ansi.StringWidth(prefix)-1)), ""), "\n") {
			rows = append(rows, prefix+style.Render(s))
			prefix = strings.Repeat(" ", ansi.StringWidth(prefix))
		}
	}
	rows = append(rows, "")
	e.cacheWidth, e.cacheLines = width, rows
	return rows
}

func editLines(e editor, width, maxLines int) []string {
	return renderEditor(e, width, maxLines, uiLabel("▏"))
}
func renderEditor(e editor, width, maxLines int, caret string) []string {
	rows, _, _ := wrapEditor(e, width, maxLines, caret)
	return rows
}

// Wrap the same text on screen and up to the insertion point. The cursor's
// byte offset in its visible row lets the composer style each side separately.
func wrapEditor(e editor, width, maxLines int, caret string) ([]string, int, int) {
	w := max(1, width-4)
	before := string(e.text[:e.pos])
	after := string(e.text[e.pos:])
	lines := strings.Split(ansi.Hardwrap(before+caret+after, w, true), "\n")
	prefix := ansi.Hardwrap(before+"|", w, true)
	cursorRow := strings.Count(prefix, "\n")
	cursorByte := len(prefix) - strings.LastIndexByte(prefix, '\n') - 2
	start := max(0, min(max(0, len(lines)-maxLines), cursorRow-maxLines+1))
	return lines[start:min(len(lines), start+maxLines)], cursorRow - start, cursorByte
}

func (m *Model) footer(t *thread, budget int) []string {
	divider := "  " + rule.Render(strings.Repeat(uiLabel("─"), max(1, m.width-4)))
	if editorial {
		divider = ""
	}
	if t == nil {
		hint := "  Ctrl+T new chat · Ctrl+Y history"
		if m.state.WorkspaceSwitcher {
			hint = "  Ctrl+O workspace · Ctrl+T chat"
		}
		return []string{divider, low.Render(hint)}
	}
	if t.question != nil {
		return append([]string{divider}, m.questionRows(t.question, budget-1)...)
	}
	if len(t.pending) > 0 {
		req := t.pending[0]
		mark := approvalStyle(m.approvalPulse(t, m.now())).Render(approvalGlyph())
		rows := []string{" " + mark + alert.Bold(true).Render(" Permission requested")}
		prompt := strings.Split(ansi.Wrap(plain(req.Text), max(1, m.width-4), ""), "\n")
		var choices []string
		for i, opt := range req.Options {
			label := line(opt.Name)
			mark := uiLabel("○ ")
			if i == t.option {
				mark = uiLabel("● ")
				label = bold.Render(label)
			}
			choices = append(choices, mark+label)
		}
		options := []string{"  " + strings.Join(choices, "   ")}
		if ansi.StringWidth(options[0]) > m.width-2 {
			options = nil
			for _, label := range choices {
				for _, wrap := range strings.Split(ansi.Wrap(label, max(1, m.width-2), ""), "\n") {
					options = append(options, "  "+wrap)
				}
			}
		}
		hint := uiLabel("  ↑↓ choose · Enter confirm · Esc stop turn")
		if m.width < ansi.StringWidth(hint) {
			hint = uiLabel("  ↑↓ · Enter · Esc stop")
		}
		if t.status != "" {
			options = append(options, alert.Render(" ! "+line(t.status)))
		}
		page := max(1, min(m.height/4, budget-len(options)-3))
		t.detailsPage = page
		t.details = min(t.details, max(0, len(prompt)-page))
		if len(prompt) > page {
			rows[0] += low.Render(fmt.Sprintf("   %d–%d of %d · PgUp/PgDn", t.details+1, min(len(prompt), t.details+page), len(prompt)))
		}
		for _, p := range prompt[t.details:min(len(prompt), t.details+page)] {
			rows = append(rows, "   "+p)
		}
		rows = append(rows, options...)
		return append(append([]string{divider}, rows...), low.Render(hint))
	}
	rows := []string{}
	if t.busy {
		now := m.now()
		hint := "Esc twice to stop"
		if m.stopGesture.thread == t && !now.After(m.stopGesture.until) {
			hint = "Esc again to stop"
		} else if m.width >= 42 && t.promptActive && m.act.Steer != nil {
			hint = "Enter steer · " + hint
		}
		mark := accent.Render(t.work.indicator(now, m.motionEnabled()))
		activity := "  " + mark + " " + low.Render(crop(line(t.work.label(now)), max(1, m.width-ansi.StringWidth(hint)-8)))
		rows = append(rows, padBetween(activity, low.Render(hint+"  "), m.width))
	} else if g := m.stopGesture; g.clear && g.thread == t && !m.now().After(g.until) {
		rows = append(rows, low.Render("  Esc again to clear draft"))
	}
	if n := len(t.steering); n > 0 {
		d := t.steering[0]
		label := fmt.Sprintf(uiLabel("  ↳ Queued (%d) · "), n) + line(string(d.editor.text))
		if len(d.pics) > 0 {
			label += fmt.Sprintf(" [%d image(s)]", len(d.pics))
		}
		rows = append(rows, iris.Render(crop(label, m.width)))
	}
	input := userStyle(lipgloss.NewStyle())
	prompt := userStyle(accent).Bold(true)
	if editorial && composerSurface.GetBackground() != (lipgloss.NoColor{}) {
		input = input.Background(composerSurface.GetBackground())
		prompt = prompt.Background(composerSurface.GetBackground())
	}
	caret := input.Render(" ")
	if !m.nav.focus && !m.blurred && m.selection == nil {
		caret = prompt.Render(oneCellGlyph("▎", "|"))
	}
	hints := m.commandHints(t, min(5, max(0, m.height-10)))
	rows = append(rows, hints...)
	rows = append(rows, divider)
	draft, cursorRow, cursorByte := wrapEditor(t.draft, m.width-2, min(4, max(1, m.height/6)), "|")
	for i, s := range draft {
		prefix := "    "
		if i == 0 {
			prefix = "  " + prompt.Render(uiLabel("›")) + " "
		}
		if editorial {
			prefix = "  " + accent.Render(oneCellGlyph("▎", "|")) + composerSurface.Render(" ")

		}
		if i == cursorRow {
			s = input.Render(s[:cursorByte]) + caret + input.Render(s[cursorByte+1:])
		} else {
			s = input.Render(s)
		}
		if editorial {
			if len(t.draft.text) == 0 && i == 0 {
				s += composerSurface.Inherit(low).Render("Message Δf…")
			}
			s += composerSurface.Render(strings.Repeat(" ", max(0, m.width-5-ansi.StringWidth(s))))
		}
		rows = append(rows, prefix+s)
	}
	if t.reading > 0 {
		rows = append(rows, low.Render("   Reading attachment…"))
	}
	if len(t.pics) > 0 {
		names := make([]string, 0, len(t.pics))
		for _, p := range t.pics {
			names = append(names, uiLabel("▧ ")+line(p.Name))
		}
		rows = append(rows, "    "+low.Render(fmt.Sprintf("(%d) ", len(names))+strings.Join(names, " · ")))
	}
	if t.status != "" {
		rows = append(rows, alert.Render(" ! "+line(t.status)))
	}
	if len(t.waiting) > 0 {
		rows = append(rows, alert.Render(" Earlier draft available · Ctrl+R to switch"))
	}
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
	case "dx":
		return m.branchPanel()
	case "fork-reading":
		return []string{low.Render(" Reading previous user requests…")}
	case "rename":
		return m.renamePanel()
	case "tool-log":
		return m.toolLogPanel()
	case "usage":
		return m.usagePanel()
	case "history":
		return m.historyPanel()
	case "commands", "config-choice", "cmd-output", "cmd-wait":
		return m.commandPanel()
	case "keys":
		rows := []string{
			mint.Bold(true).Render(" Keyboard"),
			"",
			" F3               Hide or show the sidebar",
			" Ctrl+N           Focus or leave the sidebar",
			" F2 (in list)     Edit the highlighted name in place",
			" Mouse            Click a row to select. Pause and click its name to rename.",
			" I (in list)      Show full name, folder and status",
			uiLabel(" ↑↓ / Enter       Browse the list / open a chat"),
			uiLabel(" ← / →            Collapse or expand a tree branch"),
			" Delete           Delete the highlighted chat",
		}
		closeHint := " Ctrl+K           Close the active chat"
		if m.state.WorkspaceSwitcher {
			rows = append(rows, " Ctrl+O           Open workspace folder", uiLabel(" F6/Ctrl+B/Alt+←→ Switch workspace"))
			closeHint = " Ctrl+K           Close chat or workspace tab"
		}
		return append(rows,
			" Ctrl+T           New chat and provider",
			" Ctrl+Y           Find a saved conversation",
			" F7 / Ctrl+D      Inspect tool inputs and results",
			" F9               Expand or collapse inline tool groups",
			closeHint,
			" Tab / Shift+Tab  Switch chat",
			" Ctrl+L           Sign in to a provider",
			"",
			" Enter            Send, or steer the current turn",
			uiLabel(" ↑ / ↓            Recall queued input or browse sent messages"),
			" Ctrl+Enter / Ctrl+J   Add a line to the message",
			" Mouse drag       Release to copy selected chat text",
			" F8               Choose text to copy from chat",
			" Ctrl+V / F4      Paste screenshot, files or text",
			" Ctrl+F           Attach an image by path",
			" Ctrl+X           Remove the last attachment",
			" PgUp / PgDn      Scroll chat",
			" Document pane    Alt+Up/Down scroll; Alt+P pin; Alt+X close",
			"                  Drag divider to resize; double-click for full width",
			"                  Alt+E expand/restore (or click Expand/Shrink)",
			" Esc twice        Stop the active turn",
			" Ctrl+Q           Quit",
			"", low.Render(" Esc back"),
		)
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
				rows = append(rows, " "+focusMarker()+chatOn.Render(" "+name+" "))
			} else {
				rows = append(rows, "   "+name)
			}
		}
		hint := uiLabel(" ↑↓ select   Enter start   L sign in   Esc back")
		if d.kind == "login" {
			hint = uiLabel(" ↑↓ select   Enter sign in   Esc back")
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
			rows = append(rows, " "+focusMarker()+" "+s)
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
		if w.Title != "" {
			labels[1] = "Workspace · " + w.displayName() + " · " + line(w.Path)
		}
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
				rows = append(rows, " "+focusMarker()+chatOn.Render(" "+label+" "))
			} else {
				rows = append(rows, "   "+label)
			}
		}
		return append(rows, "", low.Render(uiLabel(" ↑↓ choose   Enter continue   Esc back")))
	case "quit":
		return []string{alert.Bold(true).Render(" Quit Δf?"), "", " This closes live connections and discards unsent drafts.", "", low.Render(" Y quit   N or Esc back")}
	default:
		return []string{low.Render(" Opening…")}
	}
}

// The header and its following blank line are shared by drawing and hit testing.
const transcriptTop = 2

func activeStatus(t *thread) string {
	switch {
	case t == nil:
		return ""
	case t.question != nil || len(t.pending) > 0:
		return "! awaiting input"
	case t.openState == "viewing":
		return uiLabel("◇ viewing snapshot")
	case t.openState == "unavailable":
		return uiLabel("× unavailable")
	case t.loading:
		return uiLabel("◌ opening")
	case t.reading > 0:
		return uiLabel("◌ attaching")
	case t.busy:
		return "working"
	case t.failed:
		return uiLabel("× failed")
	case t.cancelled:
		return uiLabel("– cancelled")
	case t.scroll > 0:
		return fmt.Sprintf(uiLabel("↑ %d lines"), t.scroll)
	default:
		return "ready"
	}
}

func reviewLabel(t *thread) string {
	if t == nil {
		return ""
	}
	switch t.mode {
	case "auto":
		return "Auto review"
	case "ask":
		return "Ask me"
	case "read-only":
		return "Read only"
	case "always":
		return "Always allow"
	default:
		return line(t.mode)
	}
}

// Leave the chat title and review control visible even on narrow terminals.
func (m *Model) header(w *Workspace, c *Chat, t *thread, compact bool) string {
	lead := "  "
	if compact {
		lead = uiLabel(" ≡  ")
	}
	review := reviewLabel(t)
	right := ""
	if review != "" {
		right = low.Render(review) + "  "
	}
	titleStyle := bold
	if editorial {
		titleStyle = iris.Bold(false)
	}
	space := max(1, m.width-ansi.StringWidth(lead+right)-1)
	title := "Chats"
	if m.state.WorkspaceSwitcher {
		title = "Workspace"
		if w != nil {
			title = w.displayName()
		}
	}
	if c != nil {
		chat := navChatTitle(*c)
		if c.BranchPath != "" {
			path := line(c.BranchPath)
			if ansi.StringWidth(path) > space {
				path = uiLabel("… › ") + chat
			}
			return padBetween(lead+titleStyle.Render(crop(path, space)), right, m.width)
		}
		if m.state.WorkspaceSwitcher && space >= 11 {
			title = crop(title, min(max(4, space/2), max(4, space-3-ansi.StringWidth(chat))))
			title = low.Render(title+" / ") + titleStyle.Render(crop(chat, space-ansi.StringWidth(title)-3))
		} else {
			title = titleStyle.Render(crop(chat, space))
		}
	}
	return padBetween(lead+crop(title, space), right, m.width)
}

func (m *Model) composer(c *Chat, t *thread) []string {
	var rows []string
	if n := m.backgroundInput(); n > 0 {
		label := "chat"
		if n > 1 {
			label = "chats"
		}
		rows = append(rows, alert.Render(fmt.Sprintf("  ! Input needed · %d other %s · Ctrl+N", n, label)))
	}
	if m.status != "" && !m.inlineRename() {
		rows = append(rows, alert.Render("  ! "+line(m.status)))
	}
	bar := m.statusBar(c, t)
	rows = append(rows, m.footer(t, m.height-transcriptTop-len(rows)-len(bar.rows))...)
	if m.selection != nil {
		bar.rows[len(bar.rows)-1] = low.Render("  Release to copy   Esc cancel")
	} else if m.inlineRename() {
		for _, target := range bar.targets {
			if target.action == "tools" {
				bar.rows[target.row] = ansi.Cut(bar.rows[target.row], 0, target.start)
				break
			}
		}
	} else if m.nav.focus {
		bar.rows[len(bar.rows)-1] = low.Render(uiLabel("  ↑↓ browse · F2 rename · Enter open · Esc write"))
	}
	return append(rows, bar.rows...)
}

func (m *Model) transcriptHeight(c *Chat, t *thread) int {
	return max(0, m.height-transcriptTop-len(m.composer(c, t)))
}

// Small pickers sit just above the bottom edge. Long logs and help use the pane.
func (m *Model) visiblePanel() (int, []string) {
	rows := m.panel()
	available := m.height - transcriptTop - 1
	if len(rows) == 0 || available < 1 {
		return transcriptTop, nil
	}
	if m.dialog.kind == "keys" {
		var wrapped []string
		for _, row := range rows {
			wrapped = append(wrapped, strings.Split(ansi.Wrap(row, m.width, ""), "\n")...)
		}
		rows = wrapped
	} else if last := len(rows) - 1; ansi.StringWidth(rows[last]) > m.width {
		rows = append(rows[:last], strings.Split(ansi.Wrap(rows[last], m.width, ""), "\n")...)
	}
	if len(rows) > available && m.dialog.kind == "keys" {
		n := max(1, available-2)
		content := rows[1 : len(rows)-1]
		m.dialog.scroll = min(m.dialog.scroll, len(content)-n)
		part := append([]string{rows[0]}, content[m.dialog.scroll:m.dialog.scroll+n]...)
		rows = append(part, low.Render(" Esc back   PgUp/PgDn scroll"))
	} else if len(rows) > available {
		rows = append(rows[:available-1], rows[len(rows)-1])
	}
	switch m.dialog.kind {
	case "tool-log", "cmd-output", "keys", "usage":
		return transcriptTop, rows
	}
	return m.height - 1 - len(rows), rows
}

func (m *Model) paneRows(compact bool) []string {
	w := m.workspace()
	c := activeChat(w)
	var t *thread
	if c != nil {
		t = m.threads[c.ID]
	}
	rows := make([]string, m.height)
	rows[0] = m.header(w, c, t, compact)
	var bottom int
	if m.dialog.kind != "" && !m.inlineRename() {
		start, panel := m.visiblePanel()
		copy(rows[start:], panel)
		bottom = max(transcriptTop, start-1)
	} else {
		footer := m.composer(c, t)
		bottom = max(transcriptTop, m.height-len(footer))
		copy(rows[bottom:], footer[max(0, len(footer)-(m.height-bottom)):])
	}
	height := bottom - transcriptTop
	if t != nil && height > 0 {
		if m.selection != nil && m.selection.id == c.ID {
			copy(rows[transcriptTop:bottom], m.selection.visible(height))
		} else {
			copy(rows[transcriptTop:bottom], m.transcript(t, m.width, height))
		}
	}
	return rows
}

func (m *Model) View() string {
	if m.width < 22 || m.height < 12 {
		return crop("Δf · resize terminal", m.width)
	}
	divider, docWidth, hasDoc := m.documentGeometry()
	if hasDoc && divider < 0 {
		c := activeChat(m.workspace())
		footer := m.composer(c, m.threads[c.ID])
		height := max(3, m.height-len(footer))
		rows := m.documentViewport(docWidth, height)
		for _, row := range footer[len(footer)-(m.height-height):] {
			rows = append(rows, crop(row, m.width))
		}
		return strings.Join(rows, "\n")
	}
	railWidth := m.railWidth()
	if railWidth == m.width {
		return strings.Join(m.sidebarRows(railWidth), "\n")
	}
	pane := *m
	left, width := m.paneGeometry()
	pane.width = width
	rows := pane.paneRows(railWidth == 0)
	m.transcriptCache = pane.transcriptCache
	m.dialog.scroll = pane.dialog.scroll
	var rail []string
	if railWidth > 0 {
		rail = m.sidebarRows(railWidth)
	}
	var docRows []string
	if hasDoc {
		docRows = m.documentRows(docWidth)
	}
	for i, row := range rows {
		rows[i] = crop(row, pane.width)
		if m.themeName == "editorial" {
			rows[i] = strings.Repeat(" ", left-railWidth) + rows[i]
			if railWidth > 0 {
				rows[i] = rail[i] + rows[i]
			}
		} else if railWidth > 0 {
			rows[i] = rail[i] + navDivider.Render(uiLabel("│")) + rows[i]
		}
		if hasDoc {
			rows[i] += strings.Repeat(" ", max(0, divider-ansi.StringWidth(rows[i]))) + navDivider.Render(uiLabel("│")) + docRows[i]
		}
	}
	return strings.Join(rows, "\n")
}
