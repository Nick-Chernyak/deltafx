package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"deltafx/internal/engine"
	"deltafx/internal/images"
)

func TestShellCommandShowsGitDiagnosticOnFailure(t *testing.T) {
	m := testUI(Actions{Direct: func(id, name, arg string) (string, error) {
		return "a1b2 · exit status 128\nfatal: invalid regular expression", errors.New("exit status 128")
	}})
	setDraft(m.threads["one"], "/shell run git grep '['")
	cmd := m.key(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(cmd())
	text := string(m.dialog.input.text)
	if !strings.Contains(text, "exit status 128") || !strings.Contains(text, "invalid regular expression") {
		t.Fatal(text)
	}
}

func TestCommandInputIsLocalAndSkillsRemainPrompts(t *testing.T) {
	var sent []string
	m := testUI(Actions{Send: func(id, s string, _ []images.Image) error { sent = append(sent, s); return nil }})
	th := m.threads["one"]
	for _, s := range []string{"/not-a-command", "/undo", "/balance"} {
		setDraft(th, s)
		m.key(tea.KeyMsg{Type: tea.KeyEnter})
		if th.status == "" || len(sent) != 0 {
			t.Fatal(s, th.status, sent)
		}
	}
	setDraft(th, "$review check the staging area")
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "$review") {
		t.Fatal(sent)
	}
}

func TestCommandCompletionAndPaletteKeepAttachments(t *testing.T) {
	m := testUI(Actions{})
	th := m.threads["one"]
	th.pics = []images.Image{{Name: "screenshot.png"}}
	setDraft(th, "/im")
	m.key(tea.KeyMsg{Type: tea.KeyDown})
	m.key(tea.KeyMsg{Type: tea.KeyTab})
	if string(th.draft.text) != "/images " {
		t.Fatal(string(th.draft.text))
	}
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(th.status, "screenshot.png") {
		t.Fatal(th.status)
	}
	setDraft(th, "/help")
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if m.dialog.kind != "commands" {
		t.Fatal(m.dialog.kind)
	}
	m.commandDialog(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("rename")})
	m.commandDialog(tea.KeyMsg{Type: tea.KeyEnter})
	if m.dialog.kind != "rename" || string(m.dialog.input.text) != "One" || len(th.pics) != 1 {
		t.Fatal(m.dialog, th.pics)
	}
	if len(m.filterCommands("credits", true)) != 0 {
		t.Fatal("unported feature was offered")
	}
}

func TestHelpTopicIsLocalAndCommandSearchStillWorks(t *testing.T) {
	m := testUI(Actions{})
	th := m.threads["one"]
	for _, query := range []string{"topics", "/agents profiles", "permissions", "mods"} {
		setDraft(th, "/help "+query)
		if cmd := m.key(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil || m.dialog.kind != "cmd-output" || len(m.dialog.input.text) < 100 {
			t.Fatalf("/help %s: %s", query, m.dialog.kind)
		}
		m.key(tea.KeyMsg{Type: tea.KeyEsc})
	}
	setDraft(th, "/help rename")
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if m.dialog.kind != "commands" || string(m.dialog.input.text) != "rename" {
		t.Fatal(m.dialog.kind, string(m.dialog.input.text))
	}
}

func TestConfigureUsesProviderChoices(t *testing.T) {
	var applied string
	m := testUI(Actions{Configure: func(id, key, value string) ([]ConfigOption, error) {
		if id != "one" || key != "effort" {
			t.Fatal(id, key)
		}
		applied = value
		return []ConfigOption{{ID: "effort", Name: "Reasoning effort", CurrentValue: "low", Options: []engine.ConfigValue{{Value: "low", Name: "Low"}, {Value: "high", Name: "High"}}}}, nil
	}})
	setDraft(m.threads["one"], "/effort")
	cmd := m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("no configure request")
	}
	m.Update(cmd())
	if m.dialog.kind != "config-choice" || applied != "" {
		t.Fatal(m.dialog.kind, applied)
	}
	m.commandDialog(tea.KeyMsg{Type: tea.KeyDown})
	cmd = m.commandDialog(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(cmd())
	if applied != "high" {
		t.Fatal(applied)
	}
}

func TestLocalReportAndApprovalPrecedence(t *testing.T) {
	var command, argument string
	m := testUI(Actions{Direct: func(id, name, arg string) (string, error) {
		command, argument = name, arg
		return "\x1b]0;title\x07ok", nil
	}})
	th := m.threads["one"]
	setDraft(th, "/status example")
	th.pending = []Event{{Kind: "permission", RequestID: "p"}}
	if handled, _ := m.commandKey(tea.KeyMsg{Type: tea.KeyEnter}, th, activeChat(m.workspace())); handled {
		t.Fatal("captured a permission dialog")
	}
	th.pending = nil
	cmd := m.key(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(cmd())
	if command != "status" || argument != "example" {
		t.Fatal(command, argument)
	}
	if got := strings.Join(m.commandPanel(), "\n"); strings.Contains(got, "\x1b]0;title") || !strings.Contains(got, "ok") {
		t.Fatal(got)
	}
}

func TestResetRequiresExplicitChoiceAndReusesProvider(t *testing.T) {
	var provider string
	m := testUI(Actions{NewChat: func(w, p string) (State, error) { provider = p; return State{}, nil }})
	setDraft(m.threads["one"], "/reset")
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	m.commandDialog(tea.KeyMsg{Type: tea.KeyEnter})
	if provider != "" {
		t.Fatal("default choice reset the active chat")
	}
	setDraft(m.threads["one"], "/reset")
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	m.commandDialog(tea.KeyMsg{Type: tea.KeyDown})
	cmd := m.commandDialog(tea.KeyMsg{Type: tea.KeyEnter})
	_ = cmd()
	if provider != "claude" {
		t.Fatal(provider)
	}
}

func TestWorkspacePickerSearchInspectAndSwitch(t *testing.T) {
	m := testUI(Actions{})
	m.width, m.height = 40, 15
	longPath := "C:\\work\\" + strings.Repeat("длинное-имя-", 7) + "конец"
	m.state.Workspaces[1].Path = longPath
	th := m.threads["one"]
	setDraft(th, "неотправленный текст")
	m.begin("commands")
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("workspace")})
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if m.configView == nil || m.configView.option.ID != "workspaces" {
		t.Fatal("command palette did not open the workspace selector")
	}
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("КОНЕЦ")})
	m.key(tea.KeyMsg{Type: tea.KeyF2})
	m.key(tea.KeyMsg{Type: tea.KeyEnd})
	if rows := strings.Join(m.optionPanel(), "\n"); !strings.Contains(rows, "конец") {
		t.Fatal(rows)
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if m.dialog.kind != "config-choice" || string(m.dialog.input.text) != "КОНЕЦ" || m.workspace().ID != "A" {
		t.Fatal("inspecting a choice changed the workspace or search")
	}
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if m.workspace().ID != "B" || string(th.draft.text) != "неотправленный текст" {
		t.Fatal("workspace switch lost the original draft")
	}
}

func TestInlineCommandsCloseBeforeStoppingAndKeepLiteralSlash(t *testing.T) {
	m := testUI(Actions{Cancel: func(string) error {
		t.Fatal("closing the command list cancelled the turn")
		return nil
	}})
	th := m.threads["one"]
	th.busy = true
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if got := strings.Join(m.commandHints(th, 2), "\n"); !strings.Contains(got, "/help") {
		t.Fatal(got)
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if len(th.draft.text) != 0 || !th.busy {
		t.Fatal("closing inline commands should return to the empty composer")
	}
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("путь /workspace/папка"), Paste: true})
	if got := string(th.draft.text); got != "путь /workspace/папка" || m.commandHints(th, 3) != nil {
		t.Fatal("paste intercepted:", got)
	}
}

func TestFilterShowsActualCursorForWideNames(t *testing.T) {
	var e editor
	e.insert("界界界界終わり")
	e.key(tea.KeyMsg{Type: tea.KeyLeft})
	e.key(tea.KeyMsg{Type: tea.KeyLeft})
	row := pickerFilter(e, 8)
	if !strings.Contains(row, "終▏") || ansi.StringWidth(row) > 8 {
		t.Fatal(row)
	}
}
