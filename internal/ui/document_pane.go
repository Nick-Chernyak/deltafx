package ui

import (
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Document state belongs to its chat, not to the current terminal layout.
type documentPane struct {
	path, anchor, problem     string
	body                      documentBody
	width                     int // preferred width before terminal-size constraints
	expanded, pinned, reading bool
	focused                   bool // Navigation keys go to the preview after a click in it.
	userSelected              bool // A click or /links can open a document in another directory.
	revision                  uint64
	scrollDragOffset          int // One-based row within the grabbed thumb, zero when released.
	scrollDragY               int // Last pointer row, so a plain click preserves the exact line.
}

type documentPoll struct{}
type documentRead struct {
	workspace, chat string
	pane            *documentPane
	revision        uint64
	canonical, text string
	err             error
}

func (m *Model) visibleDocument() *documentPane {
	if c := activeChat(m.workspace()); c != nil {
		if t := m.threads[c.ID]; t != nil {
			return t.document
		}
	}
	return nil
}

// Callers batch this command with the stream/event pump. Neither reads nor
// automatic opens change the focused control, the draft or the active tab.
func (m *Model) openDocument(path, anchor string, automatic bool) tea.Cmd {
	d := m.prepareDocument(path, anchor, automatic)
	if d == nil {
		return nil
	}
	w := m.workspace()
	return d.read(w, activeChat(w).ID)
}

func (m *Model) prepareDocument(path, anchor string, automatic bool) *documentPane {
	c := activeChat(m.workspace())
	if c == nil {
		return nil
	}
	t := m.threads[c.ID]
	if t == nil {
		return nil
	}
	key := strings.ToLower(filepath.ToSlash(filepath.Clean(path)))
	if automatic && t.dismissedDocs[key] {
		return nil
	}
	if !automatic {
		delete(t.dismissedDocs, key)
	}
	d := t.document
	if automatic && d != nil && d.pinned {
		return nil
	}
	if d == nil || d.path != path {
		next := &documentPane{path: path}
		if d != nil {
			next.width, next.expanded, next.pinned = d.width, d.expanded, d.pinned
			next.focused = d.focused
		}
		d = next
		t.document = d
	}
	d.anchor = anchor
	d.userSelected = !automatic
	return d
}

func (d *documentPane) read(w *Workspace, chat string) tea.Cmd {
	d.reading = true
	d.revision++
	result := documentRead{workspace: w.Path, chat: chat, pane: d, revision: d.revision}
	path, selected := d.path, d.userSelected
	return func() tea.Msg {
		result.canonical, result.text, result.err = readPreviewDocument(result.workspace, path, selected)
		return result
	}
}

func (m *Model) acceptDocument(r documentRead) {
	t := m.threads[r.chat]
	d := r.pane
	if t == nil || t.document != d || d.revision != r.revision {
		return
	}
	d.reading = false
	if r.err != nil {
		// Don't keep displaying old bytes after a containment or read failure.
		d.problem = line(r.err.Error())
		return
	}
	d.problem = ""
	d.path = r.canonical
	d.body.setText(r.text)
	if d.anchor != "" {
		d.body.jump(d.anchor)
		d.anchor = ""
	}
}

// Only one timer per model. Never poll a hidden pane, or start a second poll
// while a previous read is outstanding. Each read revalidates containment.
func (m *Model) scheduleDocumentPoll() tea.Cmd {
	if m.documentTimer || m.blurred {
		return nil
	}
	if _, _, ok := m.documentGeometry(); !ok || m.visibleDocument().reading {
		return nil
	}
	m.documentTimer = true
	return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return documentPoll{} })
}
func (m *Model) refreshDocument() tea.Cmd {
	if _, _, ok := m.documentGeometry(); !ok || m.blurred {
		return nil
	}
	d := m.visibleDocument()
	if d.reading {
		return nil
	}
	w := m.workspace()
	return d.read(w, activeChat(w).ID)
}

// A divider of -1 means the document replaces the rail and transcript,
// leaving the full-width composer at the bottom.
func (m *Model) documentGeometry() (int, int, bool) {
	d := m.visibleDocument()
	if d == nil || m.width < 22 || m.height < 12 {
		return 0, 0, false
	}
	rail := m.railWidth()
	available := m.width - rail
	if rail > 0 {
		available--
	}
	const minWidth = 22
	limit := available - minWidth - 1
	if d.expanded || limit < minWidth {
		t := m.threads[activeChat(m.workspace()).ID]
		if m.dialog.kind != "" || m.nav.focus || t.question != nil || len(t.pending) > 0 || m.selection != nil {
			return 0, 0, false
		}
		return -1, m.width, true
	}
	width := d.width
	if width == 0 {
		// Give the document a readable column while keeping room for the composer.
		width = min(88, available*55/100, max(minWidth, available-36))
	}
	width = min(limit, max(minWidth, width))
	return m.width - width - 1, width, true
}

func (d *documentPane) controls() [3]string {
	labels := [3]string{"[Pin]", "[Expand]", "[X]"}
	if d.pinned {
		labels[0] = "[Unpin]"
	}
	if d.expanded {
		labels[1] = "[Shrink]"
	}
	return labels
}
func (m *Model) documentRows(width int) []string {
	return m.documentViewport(width, m.height)
}
func (m *Model) documentViewport(width, height int) []string {
	d := m.visibleDocument()
	rows := make([]string, height)
	labels := d.controls()
	rows[1] = crop(" "+iris.Render(strings.Join(labels[:], " ")), width)
	rows[0] = crop(" "+bold.Render(line(d.path)), width)
	if d.problem != "" {
		rows[2] = crop(" "+alert.Render(d.problem), width)
		return rows
	}
	if d.reading && d.body.lines == nil {
		rows[2] = low.Render(" Reading document…")
		return rows
	}
	m.drawDocumentPage(rows, d, width)
	return rows
}
func (m *Model) documentAction(d *documentPane, action int) {
	switch action {
	case 0:
		d.pinned = !d.pinned
	case 1:
		d.expanded = !d.expanded
		if d.expanded {
			m.nav.focus = false
			d.focused = true
		}
	case 2:
		t := m.threads[activeChat(m.workspace()).ID]
		if t.dismissedDocs == nil {
			t.dismissedDocs = make(map[string]bool)
		}
		t.dismissedDocs[strings.ToLower(filepath.ToSlash(filepath.Clean(d.path)))] = true
		t.document = nil
	}
	m.documentDrag = nil
}
func (m *Model) documentKey(k tea.KeyMsg) bool {
	d := m.visibleDocument()
	if d == nil {
		return false
	}
	if k.Paste {
		d.focused = false
		return false
	}
	switch k.String() {
	case "alt+p":
		m.documentAction(d, 0)
		return true
	case "alt+e":
		m.documentAction(d, 1)
		return true
	case "alt+x":
		m.documentAction(d, 2)
		return true
	}
	divider, width, visible := m.documentGeometry()
	if !visible {
		return false
	}
	t := m.threads[activeChat(m.workspace()).ID]
	key := k.String()
	if key != "alt+up" && key != "alt+down" {
		if m.nav.focus || t.question != nil || len(t.pending) > 0 {
			d.focused = false
			return false
		}
		// In the full-width layout there is no transcript to page.
		if !d.focused && !(divider < 0 && (key == "pgup" || key == "pgdown")) {
			return false
		}
	}
	height := m.documentHeight(divider)
	bodyHeight := height - 2
	var delta int
	switch key {
	case "alt+up":
		delta = -3
	case "alt+down":
		delta = 3
	case "up":
		delta = -1
	case "down":
		delta = 1
	case "pgup":
		delta = -max(1, bodyHeight-1)
	case "pgdown":
		delta = max(1, bodyHeight-1)
	case "home":
		delta = -d.scrollbar(width, height, m.themeName).maxTop
	case "end":
		delta = d.scrollbar(width, height, m.themeName).maxTop
	case "esc":
		d.focused = false
		return true
	default:
		d.focused = false
		return false
	}
	d.body.scrollBy(delta, documentPageWidth(width), bodyHeight, m.themeName)
	return true
}

// Reserve room for the visible composer in the no-divider layout. In very
// short terminals keep the last footer rows (the same end shown by paneRows).
func (m *Model) documentHeight(divider int) int {
	if divider >= 0 {
		return m.height
	}
	c := activeChat(m.workspace())
	return max(3, m.height-len(m.composer(c, m.threads[c.ID])))
}

type dividerClick struct {
	pane *documentPane
	x, y int
	at   time.Time
}

func (m *Model) resetDocumentGesture() {
	m.documentDrag = nil
	m.documentClick = dividerClick{}
	if d := m.visibleDocument(); d != nil {
		d.scrollDragOffset = 0
	}
}

func (m *Model) documentMouse(v tea.MouseMsg) bool {
	d := m.visibleDocument()
	divider, width, ok := m.documentGeometry()
	if !ok || m.selection != nil {
		m.resetDocumentGesture()
		return false
	}
	if m.documentDrag != d {
		m.documentDrag = nil
	}
	height := m.documentHeight(divider)
	press := v.Action == tea.MouseActionPress && v.Button == tea.MouseButtonLeft
	if m.documentScrollMouse(d, v, width, height) {
		if press {
			d.focused, m.nav.focus = true, false
		}
		return true
	}
	if m.documentDrag != nil {
		if v.Action == tea.MouseActionRelease || v.Action == tea.MouseActionMotion {
			if v.X != m.documentClick.x || v.Y != m.documentClick.y {
				m.documentClick.pane = nil
			}
			if v.X != divider {
				rail := m.railWidth()
				if rail > 0 {
					rail++
				}
				d.expanded = false
				d.width = min(m.width-rail-23, max(22, m.width-v.X-1))
			}
			if v.Action == tea.MouseActionRelease {
				m.documentDrag = nil
			}
			return true
		}
		m.documentDrag = nil
	}
	previous := m.documentClick
	if v.Action == tea.MouseActionPress {
		m.documentClick = dividerClick{}
	}
	if v.Y < 0 || v.Y >= height || v.X < max(0, divider) || v.X >= m.width {
		if press {
			d.focused = false
		}
		return false
	}
	if press {
		if v.X == divider {
			now := m.now()
			if previous.pane == d && previous.x == v.X && previous.y == v.Y && now.Sub(previous.at) <= doubleClickInterval() {
				m.documentAction(d, 1)
				return true
			}
			m.documentClick = dividerClick{d, v.X, v.Y, now}
			m.documentDrag = d
			return true
		}
		d.focused, m.nav.focus = true, false
		if v.Y == 1 {
			start := divider + 2
			for i, label := range d.controls() {
				if v.X >= start && v.X < start+len(label) {
					m.documentAction(d, i)
					break
				}
				start += len(label) + 1
			}
		}
	} else if v.Button == tea.MouseButtonWheelDown || v.Button == tea.MouseButtonWheelUp {
		delta := 3
		if v.Button == tea.MouseButtonWheelUp {
			delta = -3
		}
		d.body.scrollBy(delta, documentPageWidth(width), height-2, m.themeName)
	}
	return true
}
