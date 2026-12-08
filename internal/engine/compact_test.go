package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func sampleHistory() []conversation.Message {
	m := []conversation.Message{
		{Role: "user", Text: "The test marker for this project is PEAR-403. Remember it."},
		{Role: "assistant", Text: "Checking.", Calls: []conversation.Call{{ID: "test-1", Name: "inspect", Arguments: []byte("{}")}}},
		{Role: "tool", Name: "inspect", CallID: "test-1", Text: "Passed."},
		{Role: "assistant", Text: "Recorded."},
	}
	for i := 1; i <= 4; i++ {
		m = append(m, conversation.Message{Role: "user", Text: fmt.Sprintf("Count %d.", i)}, conversation.Message{Role: "assistant", Text: "Counted."})
	}
	return m
}

func TestLongChatCompactsBeforeNextTurn(t *testing.T) {
	dir := testWorkspace(t)
	c := openTestChat(t, dir, "", nil)
	c.j.Messages = sampleHistory()
	c.j.Messages[2].Text = strings.Repeat("x", 257<<10)
	orig := len(c.j.Messages)
	c.complete = func(_ context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
		if len(r.Tools) == 0 {
			return conversation.Reply{Text: "Prior result preserved."}, nil
		}
		if !strings.Contains(r.Messages[0].Text, "Prior result preserved.") || r.Messages[len(r.Messages)-1].Text != "Next turn" {
			t.Fatal("model lost compacted history or latest request")
		}
		return conversation.Reply{Text: "done"}, nil
	}
	if err := c.Prompt(context.Background(), "Next turn", nil); err != nil {
		t.Fatal(err)
	}
	if c.j.Checkpoint == nil || len(c.j.Messages) != orig+2 {
		t.Fatal("full journal was not preserved")
	}
}

func TestCompactPreservesJournalAndReplaysSummaryAfterResume(t *testing.T) {
	dir := testWorkspace(t)
	c := openTestChat(t, dir, "", nil)
	c.j.Messages = sampleHistory()
	orig := append([]conversation.Message(nil), c.j.Messages...)
	c.complete = func(_ context.Context, req conversation.Request, chunk func(string)) (conversation.Reply, error) {
		if !strings.Contains(req.System, "test marker") || len(req.Tools) > 0 || chunk != nil || len(req.Messages) != 4 || !strings.Contains(req.Messages[2].Text, "Passed.") {
			t.Fatalf("unexpected summary request: %+v", req)
		}
		return conversation.Reply{Text: "The marker is PEAR-403."}, nil
	}
	if _, err := c.Compact(context.Background(), "retain the test marker"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(orig, c.j.Messages) || c.j.Checkpoint.Through != 4 {
		t.Fatal("original transcript or cut changed")
	}
	if _, err := c.Compact(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	id := c.ID
	c.Close()
	var replay []string
	c = openTestChat(t, dir, id, func(e Event) { replay = append(replay, e.Text) })
	if !strings.Contains(strings.Join(replay, " "), orig[0].Text) {
		t.Fatal("full transcript was not displayed after resume")
	}
	c.complete = func(_ context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
		if len(req.Messages) != 10 || !strings.Contains(req.Messages[0].Text, "The marker is PEAR-403.") || req.Messages[1].Text != "Count 1." || req.Messages[9].Text != "Next." {
			t.Fatalf("incorrect provider context: %+v", req.Messages)
		}
		return conversation.Reply{Text: "Answer."}, nil
	}
	if err := c.Prompt(context.Background(), "Next.", nil); err != nil {
		t.Fatal(err)
	}
	saved, err := readJournal(id)
	if err != nil || len(saved.Messages) != len(orig)+2 || !reflect.DeepEqual(saved.Messages[:len(orig)], orig) {
		t.Fatalf("lost journal history: %v", err)
	}
	fork, err := c.Fork()
	if err != nil {
		t.Fatal(err)
	}
	fj, err := readJournal(fork.ID)
	if err != nil || !reflect.DeepEqual(fj.Checkpoint, c.j.Checkpoint) {
		t.Fatalf("fork lost compaction: %v", err)
	}
}

func TestCompactFailureLeavesPreviousCheckpointUntouched(t *testing.T) {
	c := openTestChat(t, testWorkspace(t), "", nil)
	c.j.Messages = sampleHistory()
	c.j.Checkpoint = &checkpoint{Through: 4, Notes: "Previous notes."}
	c.j.Messages = append(c.j.Messages, conversation.Message{Role: "user", Text: "another"}, conversation.Message{Role: "assistant", Text: "done"})
	if err := saveJournal(&c.j); err != nil {
		t.Fatal(err)
	}
	providerErr := errors.New("offline")
	c.complete = func(_ context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
		if !strings.Contains(req.Messages[0].Text, "Previous notes.") || !strings.Contains(req.Messages[1].Text, "Count 1.") {
			t.Fatal("previous summary was not reused incrementally")
		}
		return conversation.Reply{}, providerErr
	}
	if _, err := c.Compact(context.Background(), ""); !errors.Is(err, providerErr) {
		t.Fatalf("lost provider error: %v", err)
	}
	j, err := readJournal(c.ID)
	if err != nil || j.Checkpoint.Through != 4 || c.j.Checkpoint.Notes != "Previous notes." {
		t.Fatalf("failed summary changed state: %v", err)
	}
}

func TestCloseCancelsCompactWithoutChangingJournal(t *testing.T) {
	c := openTestChat(t, testWorkspace(t), "", nil)
	c.j.Messages = sampleHistory()
	if err := saveJournal(&c.j); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	done := make(chan error, 1)
	c.complete = func(ctx context.Context, req conversation.Request, chunk func(string)) (conversation.Reply, error) {
		close(started)
		<-ctx.Done()
		return conversation.Reply{}, ctx.Err()
	}
	go func() {
		_, err := c.Compact(context.Background(), "")
		done <- err
	}()
	<-started
	if _, err := c.Compact(context.Background(), ""); err == nil {
		t.Fatal("duplicate compaction ran concurrently")
	}
	c.Close()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation: %v", err)
	}
	j, err := readJournal(c.ID)
	if err != nil || j.Checkpoint != nil || !reflect.DeepEqual(j.Messages, sampleHistory()) {
		t.Fatalf("cancelled compaction changed history: %v", err)
	}
}

// Manual opt-in; only the synthetic journal and an empty workspace are sent.
func TestLiveCompact(t *testing.T) {
	p := os.Getenv("DFX_LIVE_COMPACT")
	if p == "" {
		t.Skip("set DFX_LIVE_COMPACT=claude or codex")
	}
	t.Setenv("DFX_CLAUDE_NATIVE", "0") // The fixture seeds the Go loop's history.
	c, err := Open(context.Background(), p, testWorkspace(t), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.j.Messages = sampleHistory()
	if _, err = c.Compact(context.Background(), "Retain the exact marker."); err != nil {
		t.Fatal(err)
	}
	if err = c.Prompt(context.Background(), "What was the test marker? Reply with just its value.", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.j.Messages[len(c.j.Messages)-1].Text, "PEAR-403") {
		t.Fatal("answer lost marker from compacted history")
	}
}
