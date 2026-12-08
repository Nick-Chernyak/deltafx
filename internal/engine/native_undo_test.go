package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"
)

func TestNativeUndoQueuesOneContextUpdateAcrossRestart(t *testing.T) {
	dir := testWorkspace(t)
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	c, err := Open(t.Context(), "claude", dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	id := c.ID
	defer c.Close()
	call := conversation.Call{Name: "write_file", Arguments: json.RawMessage(`{"path":"sample.txt","content":"new"}`)}
	if _, err := applyWrite(t.Context(), dir, call, c); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Undo(t.Context(), c.j.Changes[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sample.txt")); !os.IsNotExist(err) || c.HasPendingReports() {
		t.Fatalf("undo did not finish quietly: %v", err)
	}
	c.Close()
	c, err = Open(context.Background(), "claude", dir, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.HasPendingReports() || len(c.nativeQueuedReports()) != 1 {
		t.Fatal("lost the pending undo note or woke the model")
	}
	p := &nativeRuntime{in: make(chan providers.NativeInput, 1)}
	if err := c.sendNativeMessage(t.Context(), p, conversation.Message{Role: "user", Text: "continue"}, "user", c.nativeQueuedReports()); err != nil {
		t.Fatal(err)
	}
	item := <-p.in
	if item.Kind != "user" || item.Text != "continue" || len(item.Context) != 1 || !strings.Contains(item.Context[0], "sample.txt") || len(c.nativeQueuedReports()) != 0 {
		t.Fatal("undo update could trigger inference or be delivered twice")
	}
}
