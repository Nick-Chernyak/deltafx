package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type HistoryItem struct {
	ID, Title, Provider string
	Updated             time.Time
}

type historyPage struct {
	items   []HistoryItem
	loading bool
	err     error
	details string
}

type historyLoaded struct {
	serial int
	items  []HistoryItem
	err    error
}

func (m *Model) historyCommand(arg string) tea.Cmd {
	w := m.workspace()
	if w == nil {
		m.status = "No active folder."
		return nil
	}
	id := w.ID
	if arg = strings.TrimSpace(arg); arg != "" {
		if m.act.Resume == nil {
			m.status = "History unavailable."
			return nil
		}
		m.begin("working")
		return func() tea.Msg { state, err := m.act.Resume(id, arg); return changed{state, err} }
	}
	m.begin("history")
	m.historyView = historyPage{loading: true}
	if m.act.History == nil {
		m.historyView.loading = false
		return nil
	}
	serial := m.dialog.serial
	return func() tea.Msg { items, err := m.act.History(id); return historyLoaded{serial, items, err} }
}

func (p historyPage) matches(query string) []HistoryItem {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return p.items
	}
	var result []HistoryItem
	for _, it := range p.items {
		if strings.Contains(strings.ToLower(it.Title+" "+it.Provider+" "+it.ID), query) {
			result = append(result, it)
		}
	}
	return result
}

func (m *Model) historyKey(k tea.KeyMsg) tea.Cmd {
	d := &m.dialog
	if m.historyView.details != "" {
		m.pickerDetailKey(k, &m.historyView.details)
		return nil
	}
	items := m.historyView.matches(string(d.input.text))
	last := max(0, len(items)-1)
	step := max(1, m.height-10)
	switch k.String() {
	case "f2":
		if len(items) > 0 {
			it := items[min(d.pick, last)]
			m.historyView.details = it.Title + "\n" + it.Provider + "\n" + it.ID
		}
	case "esc":
		m.dialog = dialog{}
		m.historyView = historyPage{}
	case "up", "shift+tab":
		d.pick = max(0, d.pick-1)
	case "down", "tab":
		d.pick = min(last, d.pick+1)
	case "pgup":
		d.pick = max(0, d.pick-step)
	case "pgdown":
		d.pick = min(last, d.pick+step)
	case "enter":
		if len(items) > 0 {
			return m.historyCommand(items[min(d.pick, last)].ID)
		}
	default:
		d.input.key(k)
		d.pick = 0
	}
	return nil
}

func (m *Model) historyPanel() []string {
	d := &m.dialog
	p := m.historyView
	if p.details != "" {
		return m.textPanel("Conversation", p.details)
	}
	title := " History"
	if w := m.workspace(); m.state.WorkspaceSwitcher && w != nil {
		title += low.Render(" · " + w.displayName())
	}
	rows := []string{bold.Render(title), pickerFilter(d.input, m.width)}
	switch {
	case p.loading:
		return append(rows, low.Render("  Reading history…"), low.Render(" Esc back"))
	case p.err != nil:
		return append(rows, alert.Render("  "+line(p.err.Error())), low.Render(" Esc back"))
	}
	matches := p.matches(string(d.input.text))
	if len(matches) == 0 {
		message := "No saved conversations in this folder."
		if len(p.items) > 0 {
			message = "No matching conversations."
		}
		return append(rows, low.Render("  "+message), low.Render(" Esc back"))
	}
	n := max(1, m.height-9)
	d.pick = min(max(0, d.pick), len(matches)-1)
	start := max(0, d.pick-n+1)
	for i := start; i < min(start+n, len(matches)); i++ {
		it := matches[i]
		label := line(it.Title)
		if label == "" {
			label = "Untitled chat"
		}
		meta := line(it.Provider)
		if m.width >= 52 && !it.Updated.IsZero() {
			meta += "  " + it.Updated.Local().Format("Jan 02 15:04")
		}
		if w := m.workspace(); w != nil && w.ActiveChat == it.ID {
			meta = "current · " + meta
		}
		rows = append(rows, pickerRow(label, meta, i == d.pick, m.width))
	}
	return append(rows, low.Render(fmt.Sprintf(uiLabel(" ↑↓ navigate · Enter open · F2 details · Esc back   %d/%d"), d.pick+1, len(matches))))
}
