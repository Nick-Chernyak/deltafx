package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func (m *Model) openTools(t *thread) {
	m.begin("tool-log")
	m.dialog.pick = -1
	for i := len(t.entries) - 1; i >= 0; i-- {
		if t.entries[i].Role == "tool" {
			m.dialog.pick = i
			break
		}
	}
}

// An inspector opened during a replay or before the first call follows the
// first available call, then stays on it as new calls arrive.
func (m *Model) trackTool(id string, index int) {
	if m.dialog.kind != "tool-log" || index >= 0 && m.dialog.pick >= 0 {
		return
	}
	if c := activeChat(m.workspace()); c != nil && c.ID == id {
		m.dialog.pick, m.dialog.scroll = index, 0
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
	if name := line(e.toolName); name != "" && name != heading && !strings.HasPrefix(heading, name+" · ") {
		heading = name + " · " + heading
	}
	heading = iris.Bold(true).Render(heading) + "  " + low.Render(line(e.status))
	var lines []string
	for row := range strings.SplitSeq(ansi.Wrap(heading, max(1, m.width-2), ""), "\n") {
		lines = append(lines, " "+row)
	}
	addSection := func(name, value string) {
		lines = append(lines, "", mint.Render(" "+name))
		for row := range strings.SplitSeq(ansi.Hardwrap(plain(value), max(1, m.width-4), true), "\n") {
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
	return append(rows, low.Render(uiLabel(" ←→ calls   ↑↓ scroll   Esc back")))
}
