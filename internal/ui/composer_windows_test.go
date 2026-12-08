package ui

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"

	"deltafx/internal/images"
	"deltafx/internal/themes"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestComposerAuthorToneAtInsertionPoint(t *testing.T) {
	previousProfile, previousMarkers := lipgloss.ColorProfile(), asciiMarkers
	m := testUI(Actions{})
	t.Cleanup(func() {
		lipgloss.SetColorProfile(previousProfile)
		asciiMarkers = previousMarkers
		m.setTheme("fx", themes.Palette{})
	})
	t.Setenv("NO_COLOR", "")
	t.Setenv("DFX_BACKGROUND", "dark")
	lipgloss.SetColorProfile(termenv.TrueColor)
	asciiMarkers = false
	palette := themes.Palette{UserForeground: "#a5bccf"}
	m.setTheme("fx", palette)
	m.width, m.height = 14, 30 // Eight text cells fit on each draft row.
	th := m.threads["one"]
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Paste: true, Runes: []rune("аб界12|x\nя")})
	for _, k := range []tea.KeyType{tea.KeyHome, tea.KeyUp, tea.KeyRight, tea.KeyRight} {
		m.key(tea.KeyMsg{Type: k})
	}
	th.pics = []images.Image{{Name: "photo.png"}}
	rows := m.footer(th, 25)
	tint := lipgloss.NewStyle().Foreground(lipgloss.Color("#a5bccf"))
	marker := tint.Bold(true)
	want := "  " + marker.Render("›") + " " + tint.Render("аб") + marker.Render("▎") + tint.Render("界12|")
	if rows[1] != want || rows[2] != "    "+tint.Render("x") || rows[3] != "    "+tint.Render("я") {
		t.Fatalf("wrap, caret or foreground incorrect: %q", rows)
	}
	if strings.Contains(rows[4], "38;2;165;188;207") || !strings.Contains(rows[4], "photo.png") {
		t.Fatalf("attachment metadata inherited author tint: %q", rows[4])
	}
	for _, loseFocus := range []func(){func() { m.nav.focus = true }, func() { m.blurred = true }, func() { m.selection = &selection{} }} {
		loseFocus()
		if got := ansi.Strip(m.footer(th, 25)[1]); got != "  › аб 界12|" {
			t.Fatalf("unfocused composer: %q", got)
		}
		m.nav.focus, m.blurred, m.selection = false, false, nil
	}
	t.Setenv("NO_COLOR", "1")
	m.setTheme("fx", palette)
	for _, ascii := range []bool{false, true} {
		asciiMarkers = ascii
		got := m.footer(th, 25)[1]
		if strings.Contains(got, "38;") || ansi.Strip(got) != "  "+uiLabel("›")+" аб"+oneCellGlyph("▎", "|")+"界12|" {
			t.Fatalf("no-color composer (ASCII=%v): %q", ascii, got)
		}
	}
	if string(th.draft.text) != "аб界12|x\nя" || th.draft.pos != 2 {
		t.Fatalf("rendering changed the draft: %+v", th.draft)
	}
}

func TestComposerCaretOffsetAtUnicodeWraps(t *testing.T) {
	text := "е\u0301日本|👩‍💻\n✈️🇵🇱🏽"
	draft := editor{text: []rune(text)}
	for width := 1; width <= 12; width++ {
		for pos := 0; pos <= len(draft.text); pos++ {
			draft.pos = pos
			rows, row, col := wrapEditor(draft, width+4, 100, "|")
			if row < 0 || row >= len(rows) || col < 0 || col >= len(rows[row]) || rows[row][col] != '|' {
				t.Fatalf("width=%d pos=%d: missing caret in %q at [%d,%d]", width, pos, rows, row, col)
			}
			before := strings.Join(rows[:row], "") + rows[row][:col]
			after := rows[row][col+1:] + strings.Join(rows[row+1:], "")
			if before != strings.ReplaceAll(string(draft.text[:pos]), "\n", "") ||
				after != strings.ReplaceAll(string(draft.text[pos:]), "\n", "") {
				t.Fatalf("width=%d pos=%d: text around caret %q | %q", width, pos, before, after)
			}
			visible, at, offset := wrapEditor(draft, width+4, 1, "|")
			if len(visible) != 1 || at != 0 || offset != col || visible[0] != rows[row] {
				t.Fatalf("width=%d pos=%d: one-row composer scrolled past caret", width, pos)
			}
		}
	}
}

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
	if m.alarm != nil || !strings.Contains(ansi.Strip(m.View()), uiLabel("› ")+oneCellGlyph("▎", "|")) {
		t.Fatal("the idle prompt should have a steady caret")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("hi")})
	if m.alarm != nil || !strings.Contains(ansi.Strip(m.View()), "hi"+oneCellGlyph("▎", "|")) {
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
