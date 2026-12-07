package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"deltafx/internal/conversation"
)

func TestJournalImageBlobsDeduplicateAndForkIndependently(t *testing.T) {
	dir := testWorkspace(t)
	c := openTestChat(t, dir, "", nil)
	body := bytes.Repeat([]byte("repeatable image bytes\x00"), 800)
	data := base64.StdEncoding.EncodeToString(body)
	img := Image{Data: data, MIME: "image/png"}
	for _, msg := range []conversation.Message{
		{Role: "user", Images: []Image{img, img}},
		{Role: "tool", Images: []Image{img, img}, SavedOutput: string(body)},
	} {
		if err := c.add(msg); err != nil {
			t.Fatal(err)
		}
	}
	session, err := sessionDir(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(session, "blobs"))
	if err != nil || len(entries) != 1 || entries[0].Name() != contentDigest(body) {
		t.Fatalf("expected a single image blob: %v, %v", entries, err)
	}
	events, err := os.ReadFile(filepath.Join(session, "events.jsonl"))
	if err != nil || bytes.Contains(events, []byte(data)) || bytes.Contains(events, []byte("repeatable image bytes")) || !bytes.Contains(events, []byte(contentDigest(body))) {
		t.Fatal("event log should contain only the blob references", err)
	}
	fork, err := c.Fork()
	if err != nil {
		t.Fatal(err)
	}
	id := c.ID
	c.Close()
	if err := DeleteSession(id, dir); err != nil {
		t.Fatal(err)
	}
	j, err := readJournal(fork.ID)
	if err != nil || len(j.Messages) != 2 {
		t.Fatalf("fork after deleting parent: %v", err)
	}
	for _, m := range j.Messages {
		if len(m.Images) != 2 || m.Images[0] != img || m.Images[1] != img {
			t.Fatal("lost image bytes, MIME or order")
		}
	}
	if j.Messages[1].SavedOutput != string(body) {
		t.Fatal("saved tool output changed on fork")
	}
}

func TestUndoReclaimsOnlyExpiredBeforeImages(t *testing.T) {
	dir := testWorkspace(t)
	c := openTestChat(t, dir, "", nil)
	session, err := sessionDir(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	const (
		pic    = "also a screenshot"
		output = "also saved output"
		unique = "only an undo before-image"
	)
	msg := conversation.Message{Role: "tool", Images: []Image{{Data: base64.StdEncoding.EncodeToString([]byte(pic)), MIME: "image/png"}}, SavedOutput: output}
	if err := c.add(msg); err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct{ name, before string }{{"image", pic}, {"output", output}, {"unique", unique}} {
		if err := os.WriteFile(filepath.Join(dir, file.name), []byte(file.before), 0600); err != nil {
			t.Fatal(err)
		}
		trackTestFile(t, c, "write_file", map[string]string{"path": file.name, "content": "changed"})
	}
	// This snapshot still has three before-images. Later replay must apply
	// the pop events before materializing any of those historical references.
	if err := writeEventSnapshot(session, c.j.cursor); err != nil {
		t.Fatal(err)
	}
	for len(c.j.Changes) > 0 {
		last := c.j.Changes[len(c.j.Changes)-1]
		if _, err := c.Undo(context.Background(), last.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(session, "blobs", contentDigest([]byte(unique)))); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("before-image survived the last undo ref", err)
	}
	id := c.ID
	c.Close()
	j := openTestChat(t, dir, id, nil).j
	if len(j.Changes) != 0 || len(j.Messages) != 1 || j.Messages[0].Images[0] != msg.Images[0] || j.Messages[0].SavedOutput != output {
		t.Fatal("replay of snapshot and tail lost a still-referenced blob")
	}
}

func TestJournalUndoRequiresIntactBlobBeforeWriting(t *testing.T) {
	dir := testWorkspace(t)
	c := openTestChat(t, dir, "", nil)
	session, err := sessionDir(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "note.txt")
	before := []byte("before")
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	blob := filepath.Join(session, "blobs", contentDigest(before))
	if err := os.MkdirAll(filepath.Dir(blob), 0700); err != nil {
		t.Fatal(err)
	}
	// A damaged existing object cannot be used to protect an edit or restore.
	if err := os.WriteFile(blob, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	call := conversation.Call{Name: "write_file", Arguments: json.RawMessage(`{"path":"note.txt","content":"after"}`)}
	if _, err := applyWrite(context.Background(), dir, call, c); err == nil || len(c.j.Changes) != 0 {
		t.Fatal("published a tracked change without its before-image")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, before) {
		t.Fatal("edited file without a usable undo blob", err)
	}
	if err := os.Remove(blob); err != nil {
		t.Fatal(err)
	}
	if _, err := applyWrite(context.Background(), dir, call, c); err != nil {
		t.Fatal(err)
	}
	change := c.j.Changes[0]
	if change.BeforeBlob != contentDigest(before) || change.Before != nil || change.BeforeSize != len(before) {
		t.Fatal("missing before-image reference")
	}
	if err := os.WriteFile(blob, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Undo(context.Background(), change.ID); err == nil {
		t.Fatal("corrupt undo blob was accepted")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "after" || c.j.Changes[0].Phase != "" {
		t.Fatal("changed the workspace or undo state after integrity check failed", err)
	}
}

func TestConcurrentBlobPublication(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("same content"), 20000)
	want := contentDigest(data)
	start := make(chan struct{})
	results := make(chan error, 6)
	for range cap(results) {
		go func() {
			<-start
			got, err := writeBlob(dir, data)
			if err == nil && got != want {
				err = errors.New("wrong blob hash")
			}
			results <- err
		}()
	}
	close(start)
	for range cap(results) {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	files, err := os.ReadDir(filepath.Join(dir, "blobs"))
	if err != nil || len(files) != 1 || files[0].Name() != want {
		t.Fatal("expected one completely published object", files, err)
	}
	if got, err := readBlob(dir, want, len(data)); err != nil || !bytes.Equal(got, data) {
		t.Fatal("wrong published bytes", err)
	}
}

func TestJournalInterruptedWriteIsNotReissued(t *testing.T) {
	dir := testWorkspace(t)
	c := openTestChat(t, dir, "", nil)
	session, err := sessionDir(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	before := []byte("pre-edit")
	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	call := conversation.Call{ID: "original", Name: "write_file", Arguments: json.RawMessage(`{"path":"note.txt","content":"post-edit"}`)}
	if err := c.add(conversation.Message{Role: "assistant", Calls: []conversation.Call{call}}); err != nil {
		t.Fatal(err)
	}
	intent, err := storeChange(session, fileChange{ID: makeID(), Path: "note.txt", Existed: true, Before: before, After: contentDigest([]byte("post-edit")), Phase: "writing"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.saveChanges([]fileChange{intent}); err != nil {
		t.Fatal(err)
	}
	id := c.ID
	c.Close() // simulates termination after the durable intent, before publication
	reopened := openTestChat(t, dir, id, nil)
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, before) || len(reopened.j.Changes) != 0 {
		t.Fatal("recovery repeated a write that had never been applied", err)
	}
	if len(reopened.j.Messages) != 2 || reopened.j.Messages[1].CallID != call.ID || reopened.j.Messages[1].Outcome != "cancelled" {
		t.Fatal("missing terminal record for interrupted proposal")
	}
	reopened.Close()
	if j := openTestChat(t, dir, id, nil).j; len(j.Messages) != 2 {
		t.Fatal("repeated recovery on next restart")
	}
}
