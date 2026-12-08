package engine

import (
	"context"
	"deltafx/internal/conversation"
	"testing"
)

func TestNewAndSavedPermissionModes(t *testing.T) {
	ws := testWorkspace(t)
	ctx := context.Background()
	c, err := Open(ctx, "codex", ws, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.workerAccess() != "auto" {
		t.Fatal("new chat mode", c.workerAccess())
	}
	opts, err := c.Configure(ctx, "mode", "")
	if err != nil || len(opts) != 1 || len(opts[0].Options) != 4 || opts[0].CurrentValue != "auto" {
		t.Fatal(opts, err)
	}
	for _, mode := range []string{"always", "ask", "read-only", "auto"} {
		if _, err = c.Configure(ctx, "mode", mode); err != nil {
			t.Fatal(err)
		}
		var display string
		err = ViewSnapshot(c.ID, ws, "codex", func(e Event) {
			if e.Kind == "mode" {
				display = e.Text
			}
		})
		if err != nil || display != mode {
			t.Fatal("snapshot mode", display, err)
		}
		id := c.ID
		c.Close()
		display = ""
		c, err = Open(ctx, "codex", ws, id, func(e Event) {
			if e.Kind == "mode" {
				display = e.Text
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		if c.workerAccess() != mode || display != mode {
			t.Fatal("reopened chat", c.workerAccess(), display)
		}
	}
}

func TestReviewReplaysWithItsToolResult(t *testing.T) {
	c := conversation.Call{ID: "a", Name: "shell", Arguments: []byte(`{"command":"git status"}`)}
	j := journal{Messages: []conversation.Message{
		{Role: "assistant", Calls: []conversation.Call{c}},
		{Role: "tool", CallID: "a", Text: "working tree clean", Outcome: "finished", Review: &conversation.ToolReview{Status: "clear", Text: "Reads Git status."}},
	}}
	var events []Event
	j.replay(func(e Event) { events = append(events, e) })
	if len(events) != 3 || events[1].Kind != "review" || events[1].Text != "Reads Git status." || events[1].ToolID != c.ID || events[2].Text != "working tree clean" {
		t.Fatal(events)
	}
}

func TestReadLegacyPermissionMode(t *testing.T) {
	ws := testWorkspace(t)
	j := journal{Version: 1, Summary: Summary{ID: makeID(), Provider: "codex", Workspace: ws}}
	for _, saved := range []string{"", "unrecognized"} {
		j.Mode = saved
		if err := saveJournal(&j); err != nil {
			t.Fatal(err)
		}
		reopened, err := readJournal(j.ID)
		if saved == "" && (err != nil || reopened.Mode != "ask") {
			t.Fatal(reopened.Mode, err)
		}
		if saved != "" && err == nil {
			t.Fatal("unrecognized saved mode was accepted")
		}
	}
}
