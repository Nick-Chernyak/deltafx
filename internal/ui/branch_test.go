package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"deltafx/internal/images"
)

func TestDXCreateOpenAndUpUseOnlyLocalActions(t *testing.T) {
	m := testUI(Actions{})
	m.state.Workspaces[0].Chats[1].BranchPath = "One › Two"
	m.act.Send = func(string, string, []images.Image) error {
		t.Fatal("branch navigation submitted a prompt")
		return nil
	}
	m.act.Steer = m.act.Send
	m.act.Activate = func(string) error { t.Fatal("branch navigation used normal activation"); return nil }
	choose := func(id string) State {
		state := m.state
		state.Workspaces = append([]Workspace(nil), state.Workspaces...)
		state.Workspaces[0].ActiveChat = id
		return state
	}
	wantName := ""
	m.act.NewBranch = func(id, name string) (State, error) {
		if id != "one" || name != wantName {
			t.Fatalf("new branch target %q %q", id, name)
		}
		return choose("two"), nil
	}
	m.act.OpenBranch = func(id, dest string) (State, error) {
		switch {
		case id == "two" && dest == "parent-session":
			return choose("one"), nil
		case id == "one" && dest == "child-session":
			return choose("two"), nil
		default:
			t.Fatalf("wrong navigation target %q %q", id, dest)
			return State{}, nil
		}
	}
	activations := 0
	m.act.ActivateBranch = func(id string) error {
		if got := activeChat(m.workspace()).ID; got != id {
			t.Fatalf("replayed tab %q before its state was applied (%q)", id, got)
		}
		activations++
		return nil
	}
	m.act.Branches = func(id string) (BranchView, error) {
		if id == "two" {
			return BranchView{ParentID: "parent-session", ParentTitle: "One"}, nil
		}
		return BranchView{Children: []BranchItem{{ID: "child-session", Name: "Таймауты API", Status: "open"}}}, nil
	}
	run := func(text string) {
		chat := activeChat(m.workspace())
		setDraft(m.threads[chat.ID], text)
		for cmd := m.key(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil; {
			cmd = m.update(cmd())
		}
	}
	parent := m.threads["one"]
	parent.busy = true
	parent.pics = []images.Image{{Name: "draft.png"}}
	for _, command := range []string{"/dx", "/dx new Таймауты API"} {
		run(command)
		if len(parent.steering) != 0 || !strings.Contains(parent.status, "Wait") || string(parent.draft.text) != command {
			t.Fatal("busy turn lost or steered the branch command")
		}
	}
	parent.busy = false
	run("/dx new")
	if activeChat(m.workspace()).ID != "one" || activations != 0 || !strings.Contains(parent.status, "name") {
		t.Fatal("missing explicit name unexpectedly created a branch")
	}
	run("/dx")
	if activeChat(m.workspace()).ID != "two" || activations != 1 {
		t.Fatal("did not open new branch")
	}
	if !strings.Contains(m.View(), "One › Two") {
		t.Fatal("child header did not show its parent", m.View())
	}
	run("/dx up")
	if activeChat(m.workspace()).ID != "one" || len(parent.pics) != 1 || activations != 2 {
		t.Fatal("parent navigation lost its draft attachment")
	}
	run("/dx list")
	if !strings.Contains(m.View(), "No report published yet.") {
		t.Fatal(m.View())
	}
	// Clicking the second line of a two-line item opens the same child as Enter.
	for cmd := m.branchMouse(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, Y: 2}); cmd != nil; {
		cmd = m.update(cmd())
	}
	if activeChat(m.workspace()).ID != "two" || activations != 3 {
		t.Fatal("list navigation did not select child quietly")
	}
	run("/dx up")
	wantName = "Таймауты API"
	run("/dx new Таймауты API")
	if activeChat(m.workspace()).ID != "two" || activations != 5 {
		t.Fatal("named branch did not open")
	}
}

func TestDXReportPreviewCancellationAndIdempotentRetry(t *testing.T) {
	reportID := ""
	attempts := 0
	m := testUI(Actions{
		Branches: func(string) (BranchView, error) {
			return BranchView{ParentID: "p", ParentTitle: "Support Duty", Status: "open"}, nil
		},
		PublishBranch: func(chat, id, status, body string) error {
			if chat != "one" || id == "" || status != "waiting" || body != "line one\nline two" {
				t.Fatalf("unexpected report %q %q %q %q", chat, id, status, body)
			}
			attempts++
			if attempts == 1 {
				reportID = id
				return errors.New("retry publication")
			}
			if id != reportID {
				t.Fatal("retry allocated a second publication ID")
			}
			return nil
		},
	})
	open := func() {
		setDraft(m.threads["one"], "/dx report")
		cmd := m.key(tea.KeyMsg{Type: tea.KeyEnter})
		m.update(cmd())
		m.key(tea.KeyMsg{Type: tea.KeyTab})
		m.key(tea.KeyMsg{Type: tea.KeyRunes, Paste: true, Runes: []rune("line one\nline two")})
		m.key(tea.KeyMsg{Type: tea.KeyEnter})
		if s := m.View(); !strings.Contains(s, "Support Duty") || !strings.Contains(s, "Waiting") || !strings.Contains(s, "line two") {
			t.Fatal("missing destination, status or report preview", s)
		}
	}
	m.threads["one"].busy = true
	open()
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if attempts != 0 || m.dialog.kind != "" || !m.threads["one"].busy {
		t.Fatal("canceling report side effects")
	}
	open()
	yes := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")}
	cmd := m.key(yes)
	if m.key(yes) != nil {
		t.Fatal("concurrent double submit")
	}
	m.update(cmd())
	if !strings.Contains(m.View(), "retry publication") {
		t.Fatal("failed report disappeared")
	}
	m.update(m.key(yes)())
	if attempts != 2 || m.dialog.kind != "" || !m.threads["one"].busy {
		t.Fatal("retry or active turn state")
	}
}

func TestDXRootAndDeletedReportHistory(t *testing.T) {
	m := testUI(Actions{Branches: func(string) (BranchView, error) {
		return BranchView{Path: "One", Reports: []BranchItem{{Name: "Old investigation", Status: "completed", Deleted: true, Report: "Finished work", PublishedAt: time.Unix(1, 0)}}}, nil
	}})
	for _, op := range []string{"up", "report"} {
		m.update(m.branchCommand("one", op)())
		if m.dialog.kind != "" || !strings.Contains(m.threads["one"].status, "no parent") {
			t.Fatal("offered root a parent-only action")
		}
	}
	load := m.branchCommand("one", "list")
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	m.update(load())
	if m.dialog.kind != "" {
		t.Fatal("late list response reopened panel")
	}
	m.update(m.branchCommand("one", "list")())
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("h")})
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	s := m.View()
	if !strings.Contains(s, "Old investigation") || !strings.Contains(s, "deleted source") || !strings.Contains(s, "Finished work") {
		t.Fatal(s)
	}
}
