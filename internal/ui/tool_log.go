package ui

import (
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"strings"
)

const pasteButton = "F4 Paste"
const toolsButton = "F7 Tool calls"

func composerActions() string {
	return "   " + mint.Render(pasteButton) + "   " + iris.Render(toolsButton)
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
	if t == nil || t.question != nil || len(t.pending) > 0 {
		return false, nil
	}
	x := v.X
	if rail := m.railWidth(); rail > 0 {
		x -= rail + 1
	}
	if x < 0 || v.Y < 3 {
		return false, nil
	}
	pane := *m
	pane.width = m.chatWidth()
	footer := pane.composer(c, t)
	height := max(0, m.height-4-len(footer))
	y := 3 + len(history(t, pane.width, height)) + len(footer) - 1
	if v.Y != y || y >= m.height-1 {
		return false, nil
	}
	start := 3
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
