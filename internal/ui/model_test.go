package ui

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"deltafx/internal/images"
)

func testUI(a Actions) *Model {
	return New(State{WorkspaceSwitcher: true, ActiveWorkspace: "A", Workspaces: []Workspace{
		{ID: "A", Path: "alpha", ActiveChat: "one", Chats: []Chat{{ID: "one", Title: "One", Provider: "claude"}, {ID: "two", Title: "Two", Provider: "codex"}}},
		{ID: "B", Path: "beta", ActiveChat: "three", Chats: []Chat{{ID: "three", Title: "Three", Provider: "codex"}}},
	}}, a)
}

func TestTabsKeepDraftAndRouteAsyncPaste(t *testing.T) {
	var sent string
	m := testUI(Actions{Send: func(id, s string, p []images.Image) error {
		if len(p) != 2 || p[0].Name != "before.png" || p[1].Name != "after.png" {
			t.Fatalf("images: %+v", p)
		}
		sent = id + ":" + s
		return nil
	}})
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("hi\nthere"), Paste: true})
	m.key(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(pasted{id: "one", pics: []images.Image{{Name: "before.png"}, {Name: "after.png"}}})
	m.key(tea.KeyMsg{Type: tea.KeyF6})
	if activeChat(m.workspace()).ID != "three" {
		t.Fatal("did not change workspace")
	}
	m.key(tea.KeyMsg{Type: tea.KeyF6})
	if activeChat(m.workspace()).ID != "two" || strings.Contains(m.View(), "before.png") {
		t.Fatal("other chat leaked")
	}
	m.key(tea.KeyMsg{Type: tea.KeyShiftTab})
	if !strings.Contains(m.View(), "after.png") {
		t.Fatal("missing image chip")
	}
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if sent != "one:hi\nthere" || !m.threads["one"].busy || len(m.threads["one"].pics) != 0 {
		t.Fatal("wrong send", sent)
	}
}

func TestPermissionRequiresExplicitSelectionAndTargetsOriginalChat(t *testing.T) {
	var reply string
	m := testUI(Actions{Answer: func(c, r, o string) error { reply = c + r + o; return nil }})
	m.record(Event{ChatID: "one", Kind: "permission", RequestID: "42", Text: strings.Repeat("detail\n", 30) + "last line", Options: []Option{{ID: "allow", Name: "Allow once"}, {ID: "deny", Name: "Deny"}}})
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if reply != "" {
		t.Fatal("accepted before user picked an option")
	}
	for i := 0; i < 10; i++ {
		m.key(tea.KeyMsg{Type: tea.KeyPgDown})
	}
	if !strings.Contains(m.View(), "last line") {
		t.Fatal("last permission detail inaccessible")
	}
	m.key(tea.KeyMsg{Type: tea.KeyTab})
	if strings.Contains(m.View(), "Allow once") {
		t.Fatal("approval leaked")
	}
	m.key(tea.KeyMsg{Type: tea.KeyShiftTab})
	m.key(tea.KeyMsg{Type: tea.KeyDown})
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if reply != "one42deny" {
		t.Fatal(reply)
	}
}

func TestWorkerPromptsOutliveParentTurn(t *testing.T) {
	m := testUI(Actions{})
	m.record(Event{ChatID: "one", Kind: "permission", RequestID: "reviewer/permission"})
	m.record(Event{ChatID: "one", Kind: "question", RequestID: "tester/question", Questions: []Question{{Question: "Which case?"}}})
	for _, kind := range []string{"done", "reset", "ready", "background-started", "done"} {
		m.record(Event{ChatID: "one", Kind: kind})
	}
	thread := m.threads["one"]
	if len(thread.pending) != 1 || thread.question == nil || thread.question.request != "tester/question" {
		t.Fatal("parent turn removed a live worker request")
	}
	for _, id := range []string{"reviewer/permission", "tester/question"} {
		m.record(Event{ChatID: "one", Kind: "request-ended", RequestID: id})
	}
	if len(thread.pending) != 0 || thread.question != nil {
		t.Fatal("ended worker request still visible")
	}
}

func TestEventsMergeAndEscapeTerminalControls(t *testing.T) {
	m := testUI(Actions{})
	m.record(Event{ChatID: "one", Kind: "text", Text: "before ", MessageID: "a"})
	m.record(Event{ChatID: "one", Kind: "tool", ToolID: "t", Text: "read", Status: "running"})
	m.record(Event{ChatID: "one", Kind: "text", Text: "after", MessageID: "a"})
	m.record(Event{ChatID: "one", Kind: "text", Text: "before after", MessageID: "a", Status: "replace"})
	if got := m.threads["one"].entries[0].Text; got != "before after" {
		t.Fatalf("completed reply duplicated its streamed draft: %q", got)
	}
	m.record(Event{ChatID: "one", Kind: "tool", ToolID: "t", Status: "completed"})
	m.record(Event{ChatID: "one", Kind: "notice", Text: "one\x1b]0;INJECTED\a\x1b[2Jtwo\x07"})
	s := ansi.Strip(m.View())
	if strings.Contains(s, "INJECTED") || strings.ContainsAny(s, "\x07\x1b") || !strings.Contains(s, "onetwo") || !strings.Contains(s, "before after") || strings.Count(s, "✓ read") != 1 {
		t.Fatal(s)
	}
}

func TestSendFailureKeepsDraftAndF1WorksInNarrowTerminal(t *testing.T) {
	m := testUI(Actions{Send: func(string, string, []images.Image) error { return errors.New("try again") }})
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("test")})
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if string(m.threads["one"].draft.text) != "test" || !strings.Contains(m.View(), "try again") {
		t.Fatal(m.View())
	}
	m.Update(tea.WindowSizeMsg{Width: 32, Height: 12})
	m.key(tea.KeyMsg{Type: tea.KeyF1})
	view := m.View()
	if !strings.Contains(view, "Esc back") {
		t.Fatal(view)
	}
	for _, s := range strings.Split(view, "\n") {
		if ansi.StringWidth(s) > 32 {
			t.Fatal(view)
		}
	}
}

func TestPathAndEditor(t *testing.T) {
	got := splitPaths("\"a space.png\" \"b.jpg\"\r\nmore space.png")
	if !reflect.DeepEqual(got, []string{"a space.png", "b.jpg", "more space.png"}) {
		t.Fatal(got)
	}
	var e editor
	for _, k := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune("ёж")},
		{Type: tea.KeyLeft}, {Type: tea.KeyCtrlJ}, {Type: tea.KeyEnd}, {Type: tea.KeyBackspace},
		{Type: tea.KeyRunes, Runes: []rune("лки"), Paste: true},
	} {
		e.key(k)
	}
	if string(e.text) != "ё\nлки" {
		t.Fatal(string(e.text))
	}
	e.key(tea.KeyMsg{Type: tea.KeyRunes, Paste: true, Runes: []rune("\rещё\r\nстрока")})
	if string(e.text) != "ё\nлки\nещё\nстрока" {
		t.Fatal(string(e.text))
	}
}

func TestCloseConfirmationKeepsDraftOnAbortAndDropsLateEvents(t *testing.T) {
	var calls int
	m := testUI(Actions{})
	m.act.CloseTab = func(w, id string) (State, error) {
		calls++
		if w != "A" || id != "" {
			t.Fatalf("close workspace sent %q %q", w, id)
		}
		s := m.state
		s.Workspaces = s.Workspaces[1:]
		s.ActiveWorkspace = "B"
		return s, nil
	}
	m.threads["one"].draft.insert("draft")
	m.key(tea.KeyMsg{Type: tea.KeyCtrlK})
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if calls != 0 || string(m.threads["one"].draft.text) != "draft" {
		t.Fatal("cancel lost draft")
	}
	m.key(tea.KeyMsg{Type: tea.KeyCtrlK})
	m.key(tea.KeyMsg{Type: tea.KeyDown})
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.View(), "Saved chats stay in history") {
		t.Fatal(m.View())
	}
	cmd := m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if cmd == nil {
		t.Fatal("missing close")
	}
	m.Update(cmd())
	m.record(Event{ChatID: "one", Kind: "text", Text: "late"})
	m.Update(pasted{id: "one", pics: []images.Image{{Name: "late.png"}}})
	if calls != 1 || m.threads["one"] != nil || m.workspace().ID != "B" {
		t.Fatal("closed tab reappeared")
	}
}

func TestAsyncFailureRestoresAttachmentsWithoutOverwritingNextDraft(t *testing.T) {
	sends := 0
	m := testUI(Actions{Send: func(_ string, _ string, _ []images.Image) error { sends++; return nil }})
	chat := m.threads["one"]
	chat.draft.insert("compare")
	chat.pics = []images.Image{{Name: "one.png", Data: "first"}, {Name: "two.png", Data: "second"}}
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	m.record(Event{ChatID: "one", Kind: "error", Text: "provider offline"})
	m.record(Event{ChatID: "one", Kind: "done", Status: "failed"})
	if sends != 1 || string(chat.draft.text) != "compare" || len(chat.pics) != 2 || chat.pics[1].Data != "second" {
		t.Fatal("failed prompt not restored")
	}

	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	chat.draft.insert("next thought")
	m.record(Event{ChatID: "one", Kind: "done", Status: "failed"})
	if sends != 2 || string(chat.draft.text) != "next thought" || !strings.Contains(m.View(), "Ctrl+R") {
		t.Fatal("newer draft overwritten")
	}
	m.key(tea.KeyMsg{Type: tea.KeyCtrlR})
	if string(chat.draft.text) != "compare" || len(chat.pics) != 2 {
		t.Fatal("failed submission unavailable")
	}
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	m.record(Event{ChatID: "one", Kind: "error", Text: "transient provider notice"})
	m.record(Event{ChatID: "one", Kind: "done"})
	if sends != 3 || string(chat.draft.text) != "next thought" || len(chat.pics) > 0 || chat.sent != nil || len(chat.waiting) > 0 {
		t.Fatal("successful retry kept payload or lost newer draft")
	}
}
