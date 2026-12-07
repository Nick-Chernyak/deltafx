package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const pasteButton = "F4 Paste"
const toolsButton = "F7 Tool calls"

// Chat actions share the last row with the current keyboard hint. Return the
// actual button offset so a resized or replaced hint never leaves a hidden hit target.
func (m *Model) chatShortcuts(t *thread, width int) (string, int) {
	const actions = "  " + pasteButton + "   " + toolsButton
	hint := "F3 sidebar   / commands   F1 keys"
	switch {
	case t == nil || t.question != nil || len(t.pending) > 0:
		return "", -1
	case t.scroll > 0:
		hint = "PgUp/PgDn scroll   Ctrl+End latest"
	case t.busy:
		hint = "Esc stop"
		if t.promptActive && m.act.Steer != nil {
			hint = "Enter steer   Esc stop"
		}
	}
	if len(actions)+3+len(hint) > width {
		if t.busy || t.scroll > 0 {
			return "  " + hint, -1
		}
		hint = "F1 keys"
	}
	if len(actions)+3+len(hint) > width {
		return actions, 2
	}
	return padBetween(actions, hint+"  ", width), 2
}
func (m *Model) composerClick(v tea.MouseMsg) (bool, tea.Cmd) {
	if v.Button != tea.MouseButtonLeft || v.Action != tea.MouseActionPress {
		return false, nil
	}
	c := activeChat(m.workspace())
	if c == nil {
		return false, nil
	}
	t := m.threads[c.ID]
	if m.nav.focus || m.selection != nil || v.Y != m.height-1 {
		return false, nil
	}
	x := v.X
	if rail := m.railWidth(); rail > 0 {
		x -= rail + 1
	}
	if x < 0 || x >= m.chatWidth() {
		return false, nil
	}
	_, start := m.chatShortcuts(t, m.chatWidth())
	if start < 0 {
		return false, nil
	}
	end := start + len(pasteButton)
	if x >= start && x < end {
		m.selection = nil
		m.nav.focus = false
		t.reading++
		return true, pasteClipboard(c.ID)
	}
	if x >= end+3 && x < end+3+len(toolsButton) {
		m.selection = nil
		m.nav.focus = false
		m.openTools(t)
		return true, nil
	}
	return false, nil
}
func (m *Model) openTools(t *thread) {
	m.begin("tool-log")
	m.dialog.pick = -1
	// Start on the latest call. A new call does not move a user reading an older one.
	for i := len(t.entries) - 1; i >= 0; i-- {
		if t.entries[i].Role == "tool" {
			m.dialog.pick = i
			break
		}
	}
}
func (m *Model) toolLogKey(k tea.KeyMsg) tea.Cmd {
	c := activeChat(m.workspace())
	if c == nil {
		return nil
	}
	t := m.threads[c.ID]
	d := &m.dialog
	switch k.String() {
	case "ctrl+d", "f7", "q":
		m.dialog = dialog{}
	case "left", "right", "shift+tab", "tab":
		step := 1
		if k.String() == "left" || k.String() == "shift+tab" {
			step = -1
		}
		for i := d.pick + step; i >= 0 && i < len(t.entries); i += step {
			if t.entries[i].Role == "tool" {
				d.pick = i
				d.scroll = 0
				break
			}
		}
	case "up":
		d.scroll = max(0, d.scroll-1)
	case "down":
		d.scroll++
	case "pgup":
		d.scroll = max(0, d.scroll-max(1, m.height-9))
	case "pgdown":
		d.scroll += max(1, m.height-9)
	case "home":
		d.scroll = 0
	case "end":
		d.scroll = 1 << 29
	}
	return nil
}
func (m *Model) toolLogPanel() []string {
	title := mint.Bold(true).Render(" Tool calls")
	c := activeChat(m.workspace())
	if c == nil {
		return []string{title, low.Render(" Esc back")}
	}
	t := m.threads[c.ID]
	var e *entry
	count, index := 0, 0
	for i := range t.entries {
		if t.entries[i].Role != "tool" {
			continue
		}
		count++
		if i == m.dialog.pick || m.dialog.pick < 0 {
			e = &t.entries[i]
			index = count
		}
	}
	if e == nil {
		return []string{title, "", " No tool calls in this chat yet.", low.Render(" A text-only reply can finish without calling a tool."), "", low.Render(" Esc back")}
	}
	title += low.Render(fmt.Sprintf("   %d / %d", index, count))
	label, output, _ := strings.Cut(e.Text, "\n")
	heading := line(label)
	if e.toolName != "" && e.toolName != heading && !strings.HasPrefix(heading, e.toolName+" · ") {
		heading = e.toolName + " · " + heading
	}
	lines := []string{iris.Bold(true).Render(" "+heading) + "  " + low.Render(line(e.status))}
	addSection := func(name, value string) {
		lines = append(lines, "", mint.Render(" "+name))
		for _, row := range strings.Split(ansi.Wrap(plain(value), max(1, m.width-4), ""), "\n") {
			lines = append(lines, "  "+row)
		}
	}
	if e.reviewStatus != "" {
		review := e.reviewStatus
		if e.reviewText != "" {
			review += " · " + e.reviewText
		}
		addSection("Auto review", review)
	}
	if e.reviewInput != "" && e.reviewInput != e.input {
		addSection("Reviewed arguments (after hook)", e.reviewInput)
		addSection("Proposed arguments", e.input)
	} else if e.input != "" {
		addSection("Arguments", e.input)
	}
	if output == "" {
		if e.status == "running" {
			output = "Waiting for result…"
		} else {
			output = "(no text output)"
		}
	}
	addSection("Output", output)
	capacity := max(1, m.height-7)
	offset := min(m.dialog.scroll, max(0, len(lines)-capacity))
	m.dialog.scroll = offset
	rows := append([]string{title, ""}, lines[offset:min(offset+capacity, len(lines))]...)
	return append(rows, low.Render(" ←→ calls   ↑↓ scroll   Esc back"))
}
