package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func trackTestFile(t *testing.T, c *Client, name string, args map[string]string) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.executeCall(context.Background(), conversation.Call{Name: name, Arguments: raw}, map[string]bool{name: true}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestUndoCreateEditResumeAndFork(t *testing.T) {
	ctx := context.Background()
	ws := testWorkspace(t)
	c := openTestChat(t, ws, "", nil)
	path := filepath.Join(ws, "src", "demo.go")
	trackTestFile(t, c, "write_file", map[string]string{"path": "src/demo.go", "content": "first\r\n"})
	created, err := c.PreviewUndo(ctx)
	if err != nil || !created.Created {
		t.Fatal(created, err)
	}
	trackTestFile(t, c, "edit_file", map[string]string{"path": "src/demo.go", "old_string": "first", "new_string": "second"})
	edited, err := c.PreviewUndo(ctx)
	if err != nil || edited.Created || edited.ID == created.ID {
		t.Fatal(edited, err)
	}
	if _, err = c.Undo(ctx, created.ID); err == nil {
		t.Fatal("applied stale confirmation")
	}
	fork, err := c.Fork()
	if err != nil {
		t.Fatal(err)
	}
	forked := openTestChat(t, ws, fork.ID, nil)
	if p, err := forked.PreviewUndo(ctx); err != nil || p.ID != "" {
		t.Fatal("fork can undo original chat", p, err)
	}
	id := c.ID
	c.Close()
	c = openTestChat(t, ws, id, nil)
	if _, err = c.Undo(ctx, edited.ID); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "first\r\n" {
		t.Fatal(string(b), err)
	}
	if _, err = c.Undo(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if p, err := c.PreviewUndo(ctx); err != nil || p.ID != "" {
		t.Fatal(p, err)
	}
}

func TestUndoPreservesUserChangesAndBusyWriters(t *testing.T) {
	ctx := context.Background()
	ws := testWorkspace(t)
	c := openTestChat(t, ws, "", nil)
	path := filepath.Join(ws, "empty")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	trackTestFile(t, c, "write_file", map[string]string{"path": "empty", "content": "agent"})
	p, err := c.PreviewUndo(ctx)
	if err != nil || p.Created {
		t.Fatal(p, err)
	}
	if err = os.WriteFile(path, []byte("human"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Undo(ctx, p.ID); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "human" {
		t.Fatal("human changes overwritten")
	}
	if err = os.WriteFile(path, []byte("agent"), 0600); err != nil {
		t.Fatal(err)
	}
	writer, err := os.OpenFile(path, os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Undo(ctx, p.ID); err == nil {
		writer.Close()
		t.Fatal("undo modified a file held by another writer")
	}
	writer.Close()
	if _, err = c.Undo(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || len(b) != 0 {
		t.Fatal("lost original empty file", err)
	}
}

func TestUndoRecoversInterruptedRename(t *testing.T) {
	ctx := context.Background()
	ws := testWorkspace(t)
	c := openTestChat(t, ws, "", nil)
	path := filepath.Join(ws, "note")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	trackTestFile(t, c, "write_file", map[string]string{"path": "note", "content": "after"})
	p, err := c.PreviewUndo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c.j.Changes[0].Phase = "undoing"
	if err := saveJournal(&c.j); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, filepath.Join(ws, ".dfx-"+p.ID+"-hold")); err != nil {
		t.Fatal(err)
	}
	id := c.ID
	c.Close()
	c = openTestChat(t, ws, id, nil)
	if b, err := os.ReadFile(path); err != nil || string(b) != "after" {
		t.Fatal("did not recover parked file", string(b), err)
	}
	if _, err = c.Undo(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "before" {
		t.Fatal("retry failed", string(b), err)
	}
}
