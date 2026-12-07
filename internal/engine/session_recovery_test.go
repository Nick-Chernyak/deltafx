package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestProcessExitDuringAssistantStream(t *testing.T) {
	const draft = "visible text before process exit"
	if id := os.Getenv("DFX_TEST_CRASH_CHAT"); id != "" {
		c, err := Open(context.Background(), "codex", os.Getenv("DFX_TEST_CRASH_PROJECT"), id, nil)
		if err != nil {
			t.Fatal(err)
		}
		c.complete = func(_ context.Context, _ conversation.Request, chunk func(string)) (conversation.Reply, error) {
			chunk(draft)
			os.Exit(37) // abrupt exit, without Close, a final response or another flush
			return conversation.Reply{}, nil
		}
		t.Fatal(c.Prompt(context.Background(), "go", nil))
	}
	ws := testWorkspace(t)
	c := openTestChat(t, ws, "", nil)
	id := c.ID
	c.Close()
	child := exec.Command(os.Args[0], "-test.run=^TestProcessExitDuringAssistantStream$")
	child.Env = append(os.Environ(), "DFX_TEST_CRASH_CHAT="+id, "DFX_TEST_CRASH_PROJECT="+ws)
	out, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 37 {
		t.Fatalf("child did not reach crash point: %v %s", err, out)
	}
	for i := 0; i < 2; i++ {
		c = openTestChat(t, ws, id, nil)
		if len(c.j.Messages) != 2 || c.j.Messages[1].Text != draft || c.j.Messages[1].Outcome != "interrupted" || len(c.j.Messages[1].Calls) != 0 || c.j.Draft != "" {
			t.Fatalf("reopen %d did not recover exactly one visible partial response", i)
		}
		c.Close()
	}
}

func TestHistoryAndWorkerHeaderFollowCommittedTail(t *testing.T) {
	ws := testWorkspace(t)
	c := openTestChat(t, ws, "", nil)
	dir, _, err := journalPaths(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	header := filepath.Join(dir, c.ID, "header.json")
	older, err := os.ReadFile(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Configure(context.Background(), "mode", "read-only"); err != nil {
		t.Fatal(err)
	}
	if err := c.Rename("new title"); err != nil {
		t.Fatal(err)
	}
	for _, cache := range [][]byte{older, []byte("{broken")} {
		if err := os.WriteFile(header, cache, 0600); err != nil {
			t.Fatal(err)
		}
		got, err := readSessionHeader(dir, c.ID)
		if err != nil || got.Mode != "read-only" || got.Title != "new title" {
			t.Fatalf("stale worker policy or title: %+v %v", got, err)
		}
		list, err := History(ws)
		if err != nil || len(list) != 1 || list[0].Title != "new title" {
			t.Fatalf("history: %+v %v", list, err)
		}
	}
}

func TestViewAndForkStreamingChat(t *testing.T) {
	ws := testWorkspace(t)
	c := openTestChat(t, ws, "", nil)
	c.complete = func(_ context.Context, _ conversation.Request, chunk func(string)) (conversation.Reply, error) {
		chunk("visible prefix")
		var viewed strings.Builder
		if err := ViewSnapshot(c.ID, ws, "codex", func(e Event) {
			if e.Kind == "text" {
				viewed.WriteString(e.Text)
			}
		}); err != nil || viewed.String() != "visible prefix" {
			t.Fatalf("concurrent read: %q, %v", viewed.String(), err)
		}
		s, err := ForkSnapshot(c.ID, ws, "codex")
		if err != nil {
			t.Fatal(err)
		}
		j, err := readJournal(s.ID)
		if err != nil || len(j.Messages) != 2 || j.Messages[1].Text != "visible prefix" || j.Draft != "" {
			t.Fatal("fork lost or duplicated the draft", err)
		}
		chunk(" plus more")
		return conversation.Reply{Text: "visible prefix plus more"}, nil
	}
	if err := c.Prompt(context.Background(), "hello", nil); err != nil {
		t.Fatal(err)
	}
	j, err := readJournal(c.ID)
	if err != nil || len(j.Messages) != 2 || j.Draft != "" || j.Messages[1].Text != "visible prefix plus more" {
		t.Fatal("final text duplicated a streamed prefix", err)
	}
}
