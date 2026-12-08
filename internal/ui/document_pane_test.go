package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func TestDocumentScrollInputRoutesToPointedAndFocusedPane(t *testing.T) {
	for _, mode := range []string{"split", "expanded", "narrow"} {
		t.Run(mode, func(t *testing.T) {
			m := testUI(Actions{})
			m.width, m.height = 120, 26
			d := m.prepareDocument("guide.md", "", false)
			d.body.setText(strings.Repeat("Long enough to scroll.\n", 120))
			d.expanded = mode == "expanded"
			if mode == "narrow" {
				m.width = 38
			}
			divider, width, _ := m.documentGeometry()
			height := m.documentHeight(divider)
			page := height - 3 // one row overlaps between pages
			thread := m.threads["one"]
			thread.scroll = 9
			check := func(want int) {
				t.Helper()
				bar := d.scrollbar(width, height, m.themeName)
				if bar.top != want || thread.scroll != 9 {
					t.Fatalf("document top=%d, transcript scroll=%d; want %d and 9", bar.top, thread.scroll, want)
				}
			}
			// Drive the same adapter used by the console. Coordinates on the
			// SGR wire are one-based; the model hit-tests terminal cells.
			var decoder uv.EventDecoder
			input := func(wire string) {
				t.Helper()
				_, e := decoder.Decode([]byte(wire))
				msg := terminalInputMessage(e)
				if msg == nil {
					t.Fatalf("input %q was dropped: %#v", wire, e)
				}
				m.Update(msg)
			}
			mouse := func(code int, release bool) {
				cmd := "M"
				if release {
					cmd = "m"
				}
				input(fmt.Sprintf("\x1b[<%d;%d;6%s", code, divider+5, cmd))
			}
			mouse(65, false)
			check(3)
			mouse(64, false)
			check(0)
			if d.focused {
				t.Fatal("wheel stole keyboard focus")
			}
			if mode != "split" {
				m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, X: 5, Y: height})
				check(0) // The visible composer sits below the document.
			}
			mouse(0, false)
			mouse(0, true)
			input("\x1b[6~") // VT Page Down
			check(page)
			input("\x1b[38;72;0;1;256;1_") // Windows enhanced Up key
			check(page - 1)
			input("\x1b[B")
			check(page)
			input("\x1b[5~")
			check(0)
			input("\x1b[F")
			check(d.scrollbar(width, height, m.themeName).maxTop)
			input("\x1b[H")
			check(0)
			input("a")
			check(0)
			if string(thread.draft.text) != "a" || d.focused {
				t.Fatalf("typing in the focused preview left draft %q, focus %t", thread.draft.text, d.focused)
			}
			if mode != "split" {
				input("\x1b[6~") // Paged navigation still works above the composer.
				check(page)
			}
		})
	}
}

func TestSplitDocumentReleasesFocusToComposerDialogAndDecisions(t *testing.T) {
	m := testUI(Actions{})
	m.width, m.height = 120, 24
	d := m.prepareDocument("guide.md", "", false)
	d.body.setText(strings.Repeat("page row\n", 120))
	divider, width, _ := m.documentGeometry()
	thread := m.threads["one"]
	clickBody := func() { previewClick(m, divider+3, 5) }
	press := func(key tea.KeyType) { m.Update(tea.KeyMsg{Type: key}) }

	clickBody()
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, X: divider - 3, Y: 5})
	if thread.scroll != 3 || d.scrollbar(width, m.height, m.themeName).top != 0 || !d.focused {
		t.Fatal("wheel over the transcript must scroll it without moving keyboard focus")
	}
	previewClick(m, divider-5, m.height-4)
	press(tea.KeyPgUp)
	if d.focused || thread.scroll <= 3 {
		t.Fatal("clicking to the left of the preview did not restore chat paging")
	}
	clickBody()
	m.dialog = dialog{kind: "usage"}
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, X: divider + 3, Y: 6})
	press(tea.KeyPgDown)
	if d.scrollbar(width, m.height, m.themeName).top != 0 || m.dialog.scroll == 0 {
		t.Fatal("document intercepted scrolling in a dialog")
	}
	m.dialog = dialog{}
	thread.pending = []Event{{RequestID: "permission"}}
	press(tea.KeyPgDown)
	if d.focused || thread.details == 0 || d.scrollbar(width, m.height, m.themeName).top != 0 {
		t.Fatal("document intercepted the permission prompt's Page Down")
	}
}

func TestPreviewRefreshAndReflowAtHeading(t *testing.T) {
	m := testUI(Actions{})
	m.width, m.height = 120, 18
	dir := t.TempDir()
	m.workspace().Path = dir
	text := "# Preface\n" + strings.Repeat("before\n", 25) + "# Reading here\n" + strings.Repeat("after\n", 35)
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "guide.md"), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(text)
	cmd := m.openDocument("guide.md", "reading-here", false)
	m.update(cmd())
	check := func() {
		t.Helper()
		_, width, ok := m.documentGeometry()
		if !ok || !strings.Contains(ansi.Strip(m.documentRows(width)[2]), "Reading here") {
			t.Fatal("lost reading position")
		}
	}
	check()
	m.width = 88
	check()
	write(strings.Repeat("inserted\n", 9) + text)
	m.update(m.refreshDocument()())
	check()
	if err := os.Remove(filepath.Join(dir, "guide.md")); err != nil {
		t.Fatal(err)
	}
	m.update(m.refreshDocument()())
	if m.visibleDocument().problem == "" || strings.Contains(m.View(), "Reading here") {
		t.Fatal("stale content visible after failed refresh")
	}
}

func TestPreviewDragPinAndLateResult(t *testing.T) {
	m := testUI(Actions{})
	m.width, m.height = 120, 24
	m.openDocument("first.md", "", false)
	d := m.visibleDocument()
	old := documentRead{pane: d, revision: d.revision, chat: "one", canonical: "first.md", text: "obsolete"}
	divider, width, _ := m.documentGeometry()
	mouse := tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: divider, Y: 5}
	m.mouse(mouse)
	mouse.X -= 7
	mouse.Action = tea.MouseActionMotion
	m.mouse(mouse)
	mouse.Action = tea.MouseActionRelease
	m.mouse(mouse)
	left, w, _ := m.documentGeometry()
	if w != width+7 || m.documentDrag != nil || m.selection != nil {
		t.Fatal("drag did not resize exclusively")
	}
	mouse = tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: left + 2, Y: 1}
	m.mouse(mouse)
	if !d.pinned || m.openDocument("auto.md", "", true) != nil {
		t.Fatal("automatic open replaced pinned document")
	}
	m.openDocument("manual.md", "", false)
	m.update(old)
	if m.visibleDocument().path != "manual.md" {
		t.Fatal("stale read replaced manual open")
	}
	m.workspace().ActiveChat = "two"
	if m.visibleDocument() != nil {
		t.Fatal("document leaked to other chat")
	}
	m.workspace().ActiveChat = "one"
	m.documentKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x"), Alt: true})
	m.update(old)
	if m.visibleDocument() != nil {
		t.Fatal("closed pane revived")
	}
}

func previewClick(m *Model, x, y int) {
	v := tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: x, Y: y}
	m.mouse(v)
	v.Action = tea.MouseActionRelease
	m.mouse(v)
}

// Exercise the hit target at its rendered coordinates, not documentAction.
func clickPreviewControl(t *testing.T, m *Model, label string) {
	t.Helper()
	for y, row := range strings.Split(ansi.Strip(m.View()), "\n") {
		if start := strings.Index(row, label); start >= 0 {
			previewClick(m, ansi.StringWidth(row[:start])+1, y)
			return
		}
	}
	t.Fatalf("control %q missing from preview:\n%s", label, m.View())
}

func TestPreviewFullWidthAboveComposer(t *testing.T) {
	for _, mode := range []string{"expanded", "narrow"} {
		t.Run(mode, func(t *testing.T) {
			const body, draft = "Preview body marker", "draft marker"
			m := testUI(Actions{})
			m.width, m.height = 120, 24
			m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(draft), Paste: true})
			d := m.prepareDocument("guide.md", "", false)
			d.body.setText(body + strings.Repeat("\nmore text", m.height))
			divider, width, ok := m.documentGeometry()
			if !ok || divider < 0 {
				t.Fatalf("expected split preview, got (%d, %d, %t)", divider, width, ok)
			}
			if mode == "expanded" {
				clickPreviewControl(t, m, d.controls()[1])
			} else {
				m.width = 38 // Enough for the composer, not for two columns.
			}
			if x, w, ok := m.documentGeometry(); x != -1 || w != m.width || !ok {
				t.Fatalf("full-width geometry = (%d, %d, %t), want (-1, %d, true)", x, w, ok, m.width)
			}
			rows := strings.Split(ansi.Strip(m.View()), "\n")
			bodyY, draftY := -1, -1
			for y, row := range rows {
				// No rail, transcript, or divider beside the document body.
				if strings.TrimSpace(ansi.Cut(row, 0, m.width-1)) == body {
					bodyY = y
				}
				if strings.Contains(row, draft) {
					draftY = y
				}
			}
			if len(rows) != m.height || bodyY < 0 || draftY <= bodyY {
				t.Fatalf("expected undivided body above visible draft:\n%s", strings.Join(rows, "\n"))
			}
			if mode == "expanded" {
				clickPreviewControl(t, m, d.controls()[1])
			} else {
				m.width = 120
			}
			if x, w, ok := m.documentGeometry(); !ok || x != divider || w != width {
				t.Fatalf("restored geometry = (%d, %d, %t), want (%d, %d, true)", x, w, ok, divider, width)
			}
		})
	}
}

func TestPreviewDividerDoubleClickIgnoresDrag(t *testing.T) {
	m := testUI(Actions{})
	m.width, m.height = 120, 24
	now := time.Unix(100, 0)
	m.clock = func() time.Time { return now }
	d := m.prepareDocument("guide.md", "", false)
	x, _, ok := m.documentGeometry()
	if !ok || x < 0 {
		t.Fatal("expected split divider")
	}
	// Drag away and back. Its release is at exactly the same location as
	// the following clicks, but must not seed the double-click gesture.
	v := tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: x, Y: 5}
	m.mouse(v)
	v.Action, v.X = tea.MouseActionMotion, x-5
	m.mouse(v)
	v.X = x
	m.mouse(v)
	v.Action = tea.MouseActionRelease
	m.mouse(v)
	now = now.Add(doubleClickInterval() / 4)
	previewClick(m, x, v.Y)
	if d.expanded {
		t.Fatal("drag counted as the first divider click")
	}
	now = now.Add(doubleClickInterval() / 4)
	previewClick(m, x, v.Y)
	if divider, width, ok := m.documentGeometry(); !d.expanded || !ok || divider != -1 || width != m.width {
		t.Fatalf("two clicks on the same divider did not expand: (%d, %d, %t)", divider, width, ok)
	}
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e"), Alt: true})
	if divider, _, ok := m.documentGeometry(); !ok || d.expanded || divider != x {
		t.Fatalf("Alt+E did not restore divider at %d: got %d", x, divider)
	}
}
