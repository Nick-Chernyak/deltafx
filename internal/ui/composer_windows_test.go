package ui

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"

	"deltafx/internal/images"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The live variant reads the current Windows clipboard. It never writes to the
// clipboard, saves its contents or sends them to a provider.
func TestClipboardToComposer(t *testing.T) {
	live := os.Getenv("DFX_LIVE_PASTE") == "1"
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	sample, err := images.FromBytes("fixture.png", pngData.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	paste := func(m *Model, cmd tea.Cmd) {
		t.Helper()
		if cmd == nil {
			t.Fatal("paste command was not dispatched")
		}
		if live {
			v := cmd().(pasted)
			if v.err != nil || len(v.pics) == 0 {
				t.Fatal("no image accessible on Windows clipboard")
			}
			m.Update(v)
		} else {
			m.Update(pasted{id: "one", pics: []images.Image{sample}})
		}
	}
	var sent []images.Image
	m := testUI(Actions{Send: func(id, text string, pics []images.Image) error { sent = append(sent, pics...); return nil }})
	m.Update(tea.WindowSizeMsg{Width: 85, Height: 23})
	cmd := m.key(tea.KeyMsg{Type: tea.KeyF4})
	paste(m, cmd)
	rows := strings.Split(ansi.Strip(m.View()), "\n")
	var clicked bool
	for y, row := range rows {
		before, _, ok := strings.Cut(row, pasteButton)
		if ok {
			cmd = m.mouse(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: ansi.StringWidth(before) + 1, Y: y})
			if cmd == nil {
				t.Fatal("Paste button unreachable")
			}
			paste(m, cmd)
			clicked = true
			break
		}
	}
	if !clicked || !strings.Contains(ansi.Strip(m.View()), "(2)") {
		t.Fatal(m.View())
	}
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if len(sent) != 2 || sent[0].MIME == "" || sent[1].Data != sent[0].Data || sent[0].Data == "" {
		t.Fatal("images did not reach Send")
	}
}

func TestCaretActivityAndToolInspector(t *testing.T) {
	m := testUI(Actions{Send: func(string, string, []images.Image) error { return nil }})
	m.Update(tea.WindowSizeMsg{Width: 85, Height: 26})
	if m.alarm != nil || !strings.Contains(ansi.Strip(m.View()), uiLabel("› ▏")) {
		t.Fatal("the idle prompt should have a steady caret")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("hi")})
	if m.alarm != nil || !strings.Contains(ansi.Strip(m.View()), "hi"+uiLabel("▏")) {
		t.Fatal("typing should keep the caret visible")
	}
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	has := func(s string) {
		t.Helper()
		if !strings.Contains(ansi.Strip(m.View()), s) {
			t.Fatalf("missing %q: %s", s, m.View())
		}
	}
	has("Preparing turn")
	m.record(Event{ChatID: "one", Kind: "phase", Text: "Waiting for model"})
	has("Waiting for model")
	m.key(tea.KeyMsg{Type: tea.KeyF7})
	has("No tool calls")
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	m.record(Event{ChatID: "one", Kind: "tool", ToolID: "abc", ToolName: "read_file", Input: `{"path":"fixture.go"}`, Text: "read_file · fixture.go", Status: "running"})
	has("read_file · fixture.go")
	m.runCommand(activeChat(m.workspace()), m.threads["one"], commandSpec{name: "details"}, "")
	has("Arguments")
	has("fixture.go")
	has("Waiting for result")
	m.record(Event{ChatID: "one", Kind: "tool", ToolID: "abc", Text: "contents of fixture", Status: "finished"})
	has("contents of fixture")
	m.key(tea.KeyMsg{Type: tea.KeyCtrlD})
	if m.dialog.kind != "" {
		t.Fatal("inspector stayed open")
	}
	m.record(Event{ChatID: "one", Kind: "done"})
	has("ready")
}
