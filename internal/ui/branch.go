package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"deltafx/internal/engine"
	"deltafx/internal/images"
)

type BranchItem struct {
	ID, Name, Status, Report string
	PublishedAt              time.Time
	Deleted                  bool
}

type BranchView struct {
	Path, ParentID, ParentTitle, Status string
	Children, Reports                   []BranchItem
}

type branchPage struct {
	chat, page, details, publicationID string
	view                               BranchView
	loading, saving                    bool
	err                                error
}

type branchesLoaded struct {
	serial int
	view   BranchView
	err    error
}

type branchOpened changed

type branchPublished struct {
	serial int
	err    error
}

var branchStatuses = [...]string{engine.BranchOpen, engine.BranchWaiting, engine.BranchCompleted}

func branchStatus(value string) string {
	switch value {
	case engine.BranchWaiting:
		return "Waiting"
	case engine.BranchCompleted:
		return "Completed"
	default:
		return "Open"
	}
}

func (m *Model) branchCommand(chat, args string) tea.Cmd {
	op, arg := splitCommand(args)
	t := m.threads[chat]
	if args == "" || op == "new" {
		if op == "new" && arg == "" {
			t.status = "Give the branch a name with /dx new <name>."
			return nil
		}
		if m.act.NewBranch == nil {
			t.status = "Linked chats unavailable."
			return nil
		}
		if t.busy || t.loading {
			t.status = "Wait for this turn to finish, or press Esc twice to stop it."
			return nil
		}
		m.begin("working")
		return func() tea.Msg { s, err := m.act.NewBranch(chat, arg); return branchOpened{s, err} }
	}
	if arg != "" || (op != "list" && op != "report" && op != "up") {
		t.status = "Use /dx, /dx new <name>, /dx list, /dx up or /dx report."
		return nil
	}
	if m.act.Branches == nil {
		t.status = "Linked chats unavailable."
		return nil
	}
	m.begin("dx")
	m.dialog.branch = branchPage{chat: chat, page: op, loading: true}
	serial := m.dialog.serial
	return func() tea.Msg { view, err := m.act.Branches(chat); return branchesLoaded{serial, view, err} }
}

func (m *Model) branchesReceived(v branchesLoaded) tea.Cmd {
	d := &m.dialog
	if d.kind != "dx" || d.serial != v.serial {
		return nil
	}
	p := &d.branch
	p.view, p.err, p.loading = v.view, v.err, false
	if v.err != nil {
		return nil
	}
	if p.page == "up" || p.page == "report" {
		if v.view.ParentID == "" {
			m.threads[p.chat].status = "This chat has no parent."
			m.dialog = dialog{}
			return nil
		}
		if p.page == "up" {
			return m.openBranch(v.view.ParentID)
		}
		for i, status := range branchStatuses {
			if status == v.view.Status {
				d.pick = i
			}
		}
	}
	return nil
}

func (m *Model) openBranch(sessionID string) tea.Cmd {
	if m.act.OpenBranch == nil {
		m.dialog.branch.err = fmt.Errorf("chat navigation unavailable")
		return nil
	}
	chat := m.dialog.branch.chat
	m.begin("working")
	return func() tea.Msg { s, err := m.act.OpenBranch(chat, sessionID); return branchOpened{s, err} }
}

func (m *Model) branchPublished(v branchPublished) {
	d := &m.dialog
	if d.kind != "dx" || d.serial != v.serial {
		return
	}
	if v.err != nil {
		d.branch.err, d.branch.saving = v.err, false
		return
	}
	m.threads[d.branch.chat].status = "Report published to " + line(d.branch.view.ParentTitle) + "."
	m.dialog = dialog{}
}

func (p branchPage) items() []BranchItem {
	if p.page == "history" {
		return p.view.Reports
	}
	return p.view.Children
}

func branchItemMeta(it BranchItem) string {
	text := branchStatus(it.Status)
	if !it.PublishedAt.IsZero() {
		text += " · " + it.PublishedAt.Local().Format("02 Jan 2006 15:04")
	}
	if it.Deleted {
		text += " · deleted source"
	}
	return text
}

func (m *Model) branchKey(k tea.KeyMsg) tea.Cmd {
	d, p := &m.dialog, &m.dialog.branch
	if p.saving {
		return nil
	}
	if p.details != "" {
		m.pickerDetailKey(k, &p.details)
		return nil
	}
	if k.Type == tea.KeyEsc {
		if p.page == "history" {
			p.page, d.pick = "list", 0
		} else {
			m.dialog = dialog{}
		}
		return nil
	}
	if p.loading {
		return nil
	}
	if p.page == "confirm" {
		switch k.String() {
		case "y":
			if m.act.PublishBranch == nil {
				p.err = fmt.Errorf("publishing unavailable")
				return nil
			}
			serial, chat, id := d.serial, p.chat, p.publicationID
			status, body := branchStatuses[d.pick], strings.TrimSpace(string(d.input.text))
			p.err, p.saving = nil, true
			return func() tea.Msg { return branchPublished{serial, m.act.PublishBranch(chat, id, status, body)} }
		case "e":
			p.page, p.err, d.scroll = "report", nil, 0
		case "n":
			m.dialog = dialog{}
		default:
			m.scrollOutput(k)
		}
		return nil
	}
	if p.page == "report" {
		if p.view.ParentID == "" {
			return nil
		}
		switch k.String() {
		case "tab", "shift+tab":
			delta := 1
			if k.Type == tea.KeyShiftTab {
				delta = -1
			}
			d.pick = (d.pick + len(branchStatuses) + delta) % len(branchStatuses)
		case "enter":
			if strings.TrimSpace(string(d.input.text)) == "" {
				p.err = fmt.Errorf("enter a report first")
				return nil
			}
			if p.publicationID == "" {
				p.publicationID = engine.NewBranchReportID()
			}
			p.page, p.err = "confirm", nil
		case "f4", "ctrl+v", "ctrl+p", "shift+insert":
			serial := d.serial
			return func() tea.Msg { s, err := images.ClipboardText(); return pathPaste{serial, s, err} }
		default:
			d.input.key(k)
			p.err = nil
		}
		return nil
	}
	items := p.items()
	last := max(0, len(items)-1)
	switch k.String() {
	case "h":
		if p.page == "list" && len(p.view.Reports) > 0 {
			p.page, d.pick = "history", 0
		}
	case "up", "shift+tab":
		d.pick = max(0, d.pick-1)
	case "down", "tab":
		d.pick = min(last, d.pick+1)
	case "pgup", "pgdown":
		step := max(1, (m.height-10)/2)
		if k.Type == tea.KeyPgUp {
			step = -step
		}
		d.pick = min(last, max(0, d.pick+step))
	case "enter", "f2":
		if len(items) > 0 {
			item := items[min(d.pick, last)]
			if k.Type == tea.KeyEnter && p.page != "history" {
				return m.openBranch(item.ID)
			}
			p.details = item.Name + "\n" + branchItemMeta(item) + "\n\n" + branchReportText(item)
		}
	}
	return nil
}

func branchReportText(item BranchItem) string {
	if item.Report == "" {
		return "No report published yet."
	}
	return item.Report
}

func (m *Model) branchMouse(v tea.MouseMsg) tea.Cmd {
	p := &m.dialog.branch
	if p.loading || p.err != nil || p.details != "" || (p.page != "list" && p.page != "history") {
		return nil
	}
	first := 1
	if p.view.Path != "" {
		first++
	}
	if v.Button == tea.MouseButtonLeft {
		if v.Y < first {
			return nil
		}
		// The name and its published summary are one selectable item.
		v.Y = first + (v.Y-first)/2
	}
	return m.pickWithMouse(v, len(p.items()), first, max(1, (m.height-9)/2), m.branchKey)
}

func (m *Model) branchPanel() []string {
	d, p := &m.dialog, &m.dialog.branch
	if p.details != "" {
		return m.textPanel("Branch details", p.details)
	}
	title := "Linked chats"
	if p.page == "history" {
		title = "Published reports"
	}
	if p.page == "report" || p.page == "confirm" {
		title = "Report to parent"
	}
	rows := []string{bold.Render(" " + title)}
	if p.loading {
		return append(rows, low.Render("  Reading branches…"), low.Render(" Esc back"))
	}
	if p.err != nil {
		rows = append(rows, alert.Render("  "+line(p.err.Error())))
	}
	if p.page == "report" || p.page == "confirm" {
		if p.view.ParentID == "" {
			return append(rows, low.Render(" Esc back"))
		}
		rows = append(rows, "  To     "+bold.Render(line(p.view.ParentTitle)), "  Status "+iris.Render(branchStatus(branchStatuses[d.pick])))
		if p.page == "confirm" {
			hint := " Y publish   E edit   Esc cancel"
			if p.saving {
				hint = " Publishing…"
			}
			preview := m.textPanel("Report", string(d.input.text))
			return append(append(rows, preview[:len(preview)-1]...), low.Render(hint))
		}
		rows = append(rows, "")
		for _, row := range editLines(d.input, m.width, max(1, m.height-12)) {
			rows = append(rows, "  "+row)
		}
		return append(rows, low.Render(" Tab status   Enter review   Esc cancel"))
	}
	if p.view.Path != "" {
		rows = append(rows, "  "+low.Render(crop(line(p.view.Path), m.width-2)))
	}
	items := p.items()
	if len(items) == 0 && p.err == nil {
		rows = append(rows, low.Render("  No branches yet. Use /dx to create one."))
	}
	n := max(1, (m.height-9)/2)
	start := max(0, d.pick-n+1)
	for i := start; i < min(len(items), start+n); i++ {
		it := items[i]
		rows = append(rows, pickerRow(it.Name, branchItemMeta(it), i == d.pick, m.width), "   "+low.Render(crop(line(branchReportText(it)), m.width-4)))
	}
	hint := " Esc back"
	if len(items) > 0 {
		hint = uiLabel(" ↑↓ choose   Enter open   F2 details   Esc back")
	}
	if p.page == "list" && len(p.view.Reports) > 0 {
		hint += "   H reports"
	}
	return append(rows, low.Render(hint))
}
