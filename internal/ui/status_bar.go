package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const pasteButton = "F4 paste"
const toolsButton = "F7 tools"

type barTarget struct {
	action          string
	row, start, end int
}

type statusBar struct {
	rows    []string
	targets []barTarget
}

// Measure rendered cells once so hit targets follow wrapping and truncation.
func (b *statusBar) add(action, label string) {
	i := len(b.rows) - 1
	start := ansi.StringWidth(b.rows[i])
	b.rows[i] += label
	if action != "" {
		b.targets = append(b.targets, barTarget{action, i, start, start + ansi.StringWidth(label)})
	}
}

func (m *Model) statusBar(c *Chat, t *thread) statusBar {
	bar := statusBar{rows: []string{"  "}}
	if c == nil || t == nil {
		bar.add("keys", low.Render("F1 keys"))
		return bar
	}
	model, effort := m.modelLabels(c)
	model, effort = line(model), line(effort)
	status := activeStatus(t)
	leftSpace := m.width - 4
	// Wrap the status separately when shortening both settings would make
	// them unreadable. A long provider model ID can always be inspected.
	splitStatus := leftSpace-ansi.StringWidth(status)-6 < 12
	if !splitStatus {
		leftSpace -= ansi.StringWidth(status) + 3
	}
	effort = crop(effort, max(4, leftSpace/2))
	model = crop(model, max(1, leftSpace-3-ansi.StringWidth(effort)))
	dot := low.Render(uiLabel(" · "))
	bar.add("model", low.Render(model))
	bar.add("", dot)
	bar.add("effort", low.Render(effort))
	statusMark := dot
	statusIndent := "  "
	if status == "ready" {
		if glyph, style := m.readyFeedback(t); glyph != "" {
			mark := style.Render(glyph)
			statusMark = " " + mark + " "
			statusIndent = mark + " "
		}
	}
	if splitStatus {
		bar.rows = append(bar.rows, statusIndent)
	} else {
		bar.add("", statusMark)
	}
	statusStyle := low
	if len(t.pending) > 0 || t.question != nil {
		statusStyle = alert
	} else if t.failed || t.openState == "unavailable" {
		statusStyle = failure
	}
	bar.add("", statusStyle.Render(status))
	if len(t.pending) > 0 || t.question != nil {
		return bar
	}
	actions := []struct{ action, label string }{{"tools", toolsButton}, {"paste", pasteButton}, {"commands", "/"}, {"keys", "?"}}
	if m.width < 30 {
		actions[0].label = "F7"
		actions[1].label = "F4"
	}
	rightWidth := 2 * (len(actions) - 1)
	for _, action := range actions {
		rightWidth += ansi.StringWidth(action.label)
	}
	space := m.width - 2 - ansi.StringWidth(bar.rows[len(bar.rows)-1]) - rightWidth
	if space < 2 {
		bar.rows = append(bar.rows, "  ")
	} else {
		bar.add("", strings.Repeat(" ", space))
	}
	for i, action := range actions {
		if i > 0 {
			bar.add("", "  ")
		}
		bar.add(action.action, low.Render(action.label))
	}
	return bar
}

func (m *Model) composerClick(v tea.MouseMsg) (bool, tea.Cmd) {
	if v.Button != tea.MouseButtonLeft || v.Action != tea.MouseActionPress || m.selection != nil || m.railWidth() == m.width {
		return false, nil
	}
	x := v.X
	if rail := m.railWidth(); rail > 0 {
		x -= rail + 1
	}
	width := m.chatWidth()
	if x < 0 || x >= width {
		return false, nil
	}
	c := activeChat(m.workspace())
	var t *thread
	if c != nil {
		t = m.threads[c.ID]
	}
	action := ""
	if label := reviewLabel(t); label != "" && v.Y == 0 && x >= width-2-ansi.StringWidth(label) && x < width-2 {
		action = "mode"
	} else {
		if m.nav.focus {
			return false, nil
		}
		pane := *m
		pane.width = width
		bar := pane.statusBar(c, t)
		row := v.Y - (m.height - len(bar.rows))
		for _, target := range bar.targets {
			if row == target.row && x >= target.start && x < target.end {
				action = target.action
				break
			}
		}
	}
	switch action {
	case "model", "effort", "mode":
		if t.busy || t.loading || t.question != nil || len(t.pending) > 0 {
			t.status = "Wait for this turn to finish before changing settings."
			return true, nil
		}
		return true, m.configure(c.ID, action, "")
	case "paste":
		t.reading++
		return true, pasteClipboard(c.ID)
	case "tools":
		m.openTools(t)
	case "commands", "keys":
		m.begin(action)
	default:
		return false, nil
	}
	return true, nil
}
