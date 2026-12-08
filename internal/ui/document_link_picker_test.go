package ui

import (
	"os"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestLinkPickerCanOpenFileInSiblingDirectory(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "project")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "Outside notes.md")
	if err := os.WriteFile(file, []byte("# Example\nVisible outside the project"), 0600); err != nil {
		t.Fatal(err)
	}
	m := testUI(Actions{})
	m.workspace().Path = work
	chat := m.threads["one"]
	chat.entries = []entry{{Message: Message{"assistant", "[Notes](../Outside%20notes.md#example)"}}}
	m.documentLinkPicker("one", chat, "")
	if m.configView == nil || len(m.configView.option.Options) != 1 {
		t.Fatal("external link was not offered")
	}
	open := m.optionKey(tea.KeyMsg{Type: tea.KeyEnter})
	if open == nil {
		t.Fatal("selection did not start a read")
	}
	m.update(open())
	if d := chat.document; d == nil || d.problem != "" || d.path != filepath.ToSlash(file) || !d.userSelected {
		t.Fatalf("manual preview failed: %+v", d)
	}
	if err := os.WriteFile(file, []byte("Updated"), 0600); err != nil {
		t.Fatal(err)
	}
	m.update(m.refreshDocument()())
	if chat.document.body.text != "Updated" {
		t.Fatal("external file did not refresh")
	}
}

func TestDocumentLinkPickerTargets(t *testing.T) {
	m := testUI(Actions{})
	chat := m.threads["one"]
	chat.entries = []entry{
		{Message: Message{"user", "notes/private.md"}},
		{Message: Message{"assistant", "[One](docs/read.md#first) docs/read.md#second"}},
		{Message: Message{"text", "Again: `docs/read.md#first`. [Website](https://example.org/help.md)"}},
	}
	m.documentLinkPicker("one", chat, "second")
	if m.configView == nil || len(m.configView.option.Options) != 2 {
		t.Fatalf("expected two distinct workspace targets, got %+v", m.configView)
	}
	matches := m.configView.filtered(string(m.dialog.input.text))
	if len(matches) != 1 || matches[0].Name != "docs/read.md#second" {
		t.Fatalf("filtered links: %+v", matches)
	}
	m.optionKey(tea.KeyMsg{Type: tea.KeyEnter})
	if d := chat.document; d == nil || d.path != "docs/read.md" || d.anchor != "second" {
		t.Fatal("keyboard selection did not open the chosen anchor")
	}
}

func TestDragAssistantDocumentLinkCopiesLabel(t *testing.T) {
	var copied string
	m := testUI(Actions{CopyText: func(s string) error { copied = s; return nil }})
	m.threads["one"].entries = []entry{{Message: Message{"assistant", "界 [guide](docs/read.md#first)"}}}
	left, _ := m.paneGeometry()
	point := tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: left + ansi.StringWidth("  界 "), Y: transcriptTop}
	m.selectMouse(point)
	if m.selection == nil || len(m.selection.lines[0].links) != 1 || m.selection.lines[0].links[0].start != point.X-left {
		t.Fatal("display-cell hit map does not match the label")
	}
	point.X += len("guide") - 1
	point.Action = tea.MouseActionMotion
	m.selectMouse(point)
	point.Action = tea.MouseActionRelease
	_, cmd := m.selectMouse(point)
	if cmd == nil {
		t.Fatal("missing copy command")
	}
	cmd()
	if copied != "guide" || m.threads["one"].document != nil {
		t.Fatalf("drag must only copy the label; copied %q", copied)
	}
	point.Action = tea.MouseActionPress
	m.mouse(point)
	point.Action = tea.MouseActionRelease
	m.mouse(point)
	if d := m.threads["one"].document; d == nil || d.path != "docs/read.md" || d.anchor != "first" {
		t.Fatal("click did not open the linked heading")
	}
}
