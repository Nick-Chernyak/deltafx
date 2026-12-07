package engine

import (
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestForkHistoricalRequestAndOwnedWorkers(t *testing.T) {
	dir := testWorkspace(t)
	c, err := Open(t.Context(), "codex", dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	add := func(role, text string) {
		t.Helper()
		if err := c.add(conversation.Message{Role: role, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	add("user", "first")
	add("assistant", "first answer")
	child := journal{Summary: Summary{ID: makeID(), Workspace: dir, Provider: "codex", ParentID: c.ID, Title: "Child"}, Version: 1, AgentName: "reader", AgentStatus: "running", Messages: []conversation.Message{{Role: "user", Text: "before"}}}
	if err := saveJournal(&child); err != nil {
		t.Fatal(err)
	}
	c.j.Children = map[string]string{"reader": child.ID}
	if err := saveJournal(&c.j); err != nil {
		t.Fatal(err)
	}
	add("user", "edit me")
	child.Messages = append(child.Messages, conversation.Message{Role: "assistant", Text: "after selection"})
	child.AgentStatus = "done"
	if err := saveJournal(&child); err != nil {
		t.Fatal(err)
	}
	add("assistant", "old answer")
	c.j.Title = "Renamed after the selected turn"
	if err := saveJournal(&c.j); err != nil {
		t.Fatal(err)
	}
	points, err := ForkPoints(c.ID, dir, "codex")
	if err != nil || len(points) != 2 || points[1].Index != 2 {
		t.Fatal(points, err)
	}
	if _, ask, err := ForkBefore(c.ID, dir, "codex", 2, nil); err != nil || !ask {
		t.Fatal(ask, err)
	}
	for _, incl := range []bool{false, true} {
		s, ask, err := ForkBefore(c.ID, dir, "codex", 2, &incl)
		if err != nil || ask {
			t.Fatal(ask, err)
		}
		got, err := readJournal(s.ID)
		if err != nil || len(got.Messages) != 2 || got.Messages[1].Text != "first answer" || got.ParentID != "" || got.Title != "Fork · "+c.j.Title {
			t.Fatal(got.Summary, len(got.Messages), err)
		}
		target := Client{ID: s.ID, j: got}
		draft, err := target.RecoverInputs()
		if err != nil || len(draft) != 1 || draft[0].Text != "edit me" {
			t.Fatal(draft, err)
		}
		if !incl {
			if len(got.Children) != 0 {
				t.Fatal(got.Children)
			}
			continue
		}
		id := got.Children["reader"]
		copy, err := readJournal(id)
		if err != nil || id == child.ID || copy.ParentID != s.ID || copy.AgentStatus != "stopped" || len(copy.Messages) != 1 {
			t.Fatal(copy.Summary, copy.AgentStatus, len(copy.Messages), err)
		}
		grand, ask, err := ForkBefore(s.ID, dir, "codex", 0, nil)
		if err != nil || ask {
			t.Fatal("a second fork offered workers launched after its point", ask, err)
		}
		if grand.Title != got.Title {
			t.Fatal("fork title marked twice", grand.Title)
		}
	}
	first, ask, err := ForkBefore(c.ID, dir, "codex", 0, nil)
	if err != nil || ask {
		t.Fatal(ask, err)
	}
	empty, err := readJournal(first.ID)
	if err != nil || len(empty.Messages) != 0 || len(empty.Children) != 0 {
		t.Fatal(empty.Summary, err)
	}
	if _, _, err := ForkBefore(c.ID, dir, "codex", 1, nil); err == nil || !strings.Contains(err.Error(), "user request") {
		t.Fatal(err)
	}
	c.j.Children = map[string]string{"lost": makeID()}
	if err := saveJournal(&c.j); err != nil {
		t.Fatal(err)
	}
	add("user", "lost worker is not copyable")
	if _, ask, err := ForkBefore(c.ID, dir, "codex", 4, nil); err != nil || ask {
		t.Fatal("offered unavailable worker", ask, err)
	}
}
