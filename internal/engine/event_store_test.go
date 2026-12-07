package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func newJournalFixture(t *testing.T) (journal, string) {
	t.Helper()
	ws := testWorkspace(t)
	j := journal{Version: 1, Summary: Summary{ID: makeID(), Provider: "codex", Workspace: ws, Title: "first"}, Mode: "auto"}
	if err := saveJournal(&j); err != nil {
		t.Fatal(err)
	}
	dir, err := sessionDir(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	return j, dir
}

func TestEventStoreAppendsOnlyChangedPayload(t *testing.T) {
	j, dir := newJournalFixture(t)
	log := filepath.Join(dir, "events.jsonl")
	j.Messages = append(j.Messages, conversation.Message{Role: "user", Text: strings.Repeat("long-past-message", 8192)})
	if err := saveJournal(&j); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	j.Title = "renamed"
	if err := saveJournal(&j); err != nil {
		t.Fatal(err)
	}
	j.Messages = append(j.Messages, conversation.Message{Role: "assistant", Text: "short answer"})
	if err := saveJournal(&j); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(after, before) || len(after)-len(before) > 1024 || bytes.Count(after[len(before):], []byte{'\n'}) != 2 {
		t.Fatal("rename or append rewrote history")
	}
	if bytes.Contains(after[len(before):], []byte("long-past-message")) {
		t.Fatal("old text in new events")
	}
	var row eventRecord
	last := bytes.Split(bytes.TrimSpace(after), []byte{'\n'})
	if err := json.Unmarshal(last[len(last)-1], &row); err != nil || len(row.Events) != 1 || row.Events[0].Type != "message.append" {
		t.Fatal("message append also rewrote metadata", err)
	}
	if err := json.Unmarshal(last[len(last)-2], &row); err != nil || len(row.Events) != 1 || row.Events[0].Type != "session.set" || len(row.Events[0].Set) != 1 || row.Events[0].Set["title"] == nil {
		t.Fatal("rename rewrote unrelated data", err)
	}
	saved, err := readJournal(j.ID)
	if err != nil || saved.Title != "renamed" || len(saved.Messages) != 2 || saved.Messages[1].Text != "short answer" {
		t.Fatal("failed replay", err)
	}

	// A snapshot reader is a versioned view. Saving it after another
	// writer advanced the log must not delete that writer's record.
	j.Title = "newer"
	if err := saveJournal(&j); err != nil {
		t.Fatal(err)
	}
	saved.Title = "stale"
	if err := saveJournal(&saved); !errors.Is(err, errStaleSession) {
		t.Fatalf("stale writer: %v", err)
	}
}

func TestEventStoreIgnoresTornTailAndRejectsBrokenLine(t *testing.T) {
	j, dir := newJournalFixture(t)
	log := filepath.Join(dir, "events.jsonl")
	add := func(s string) {
		t.Helper()
		f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.WriteString(s); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	add(`{"seq":2,"unfinished":"`)
	st, _ := os.Stat(log)
	got, err := readJournal(j.ID)
	if err != nil || got.Title != j.Title {
		t.Fatalf("lost committed row: %v", err)
	}
	after, _ := os.Stat(log)
	if after.Size() != st.Size() {
		t.Fatal("read-only replay repaired the file")
	}
	got.Title = "resume"
	if err := saveJournal(&got); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(log)
	if bytes.Contains(raw, []byte("unfinished")) {
		t.Fatal("torn record survived commit")
	}
	add("{broken}\n")
	add("{partial")
	if _, err := readJournal(j.ID); err == nil || errors.Is(err, ErrSessionMissing) {
		t.Fatalf("corrupt committed line accepted: %v", err)
	}
}

func TestEventStoreSnapshotAnchorAndFallback(t *testing.T) {
	j, dir := newJournalFixture(t)
	for i := 1; i < 128; i++ {
		j.Messages = append(j.Messages, conversation.Message{Role: "user", Text: "test"})
		if err := saveJournal(&j); err != nil {
			t.Fatal(err)
		}
	}
	snap := filepath.Join(dir, "snapshot.json")
	pre, err := os.ReadFile(snap)
	if err != nil {
		t.Fatal(err)
	}
	j.Messages = append(j.Messages, conversation.Message{Role: "assistant", Text: "tail"})
	if err := saveJournal(&j); err != nil {
		t.Fatal(err)
	}
	fresh, err := readJournal(j.ID)
	if err != nil || fresh.cursor.lastSnapshot != 128 || len(fresh.Messages) != 128 || fresh.Messages[127].Text != "tail" {
		t.Fatal("snapshot/tail replay", err)
	}
	post, _ := os.ReadFile(snap)
	if !bytes.Equal(pre, post) {
		t.Fatal("snapshot rewritten on next message")
	}
	if err := os.WriteFile(snap, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	fresh, err = readJournal(j.ID)
	if err != nil || fresh.cursor.lastSnapshot != 0 || len(fresh.Messages) != 128 {
		t.Fatal("damaged optional snapshot lost history", err)
	}
}

func TestEventStoreLegacyMigrationCommitsBeforeArchive(t *testing.T) {
	ws := testWorkspace(t)
	j := journal{Version: 1, Summary: Summary{ID: makeID(), Provider: "codex", Workspace: ws, Title: "v1 title"}, Mode: "ask", Messages: []conversation.Message{{Role: "user", Text: "legacy message"}}}
	dir, old, _ := journalPaths(j.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(j)
	if err := os.WriteFile(old, data, 0600); err != nil {
		t.Fatal(err)
	}
	v2, _ := sessionDir(j.ID)
	if err := os.Mkdir(v2, 0700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(v2, "events.jsonl")
	if err := os.WriteFile(log, []byte("{torn first save"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readJournal(j.ID)
	if err != nil || !got.legacyFile || len(got.Messages) != 1 {
		t.Fatal("cannot read old session", err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal("read-only operation migrated legacy")
	}
	got.Title = "migrated"
	if err := saveJournal(&got); err != nil {
		t.Fatal(err)
	}
	back, err := os.ReadFile(old + ".v1-backup")
	if err != nil || !bytes.Equal(back, data) {
		t.Fatal("original lost", err)
	}
	got, err = readJournal(j.ID)
	if err != nil || got.legacyFile || got.Title != "migrated" || len(got.Messages) != 1 || got.Messages[0].Text != "legacy message" {
		t.Fatal("incomplete migration", err)
	}
}

func TestEventStoreStreamCommitsOnlySuffix(t *testing.T) {
	j, dir := newJournalFixture(t)
	log := filepath.Join(dir, "events.jsonl")
	prefix := strings.Repeat("already-streamed", 500)
	if err := appendJournalDraft(&j, prefix); err != nil {
		t.Fatal(err)
	}
	saved, err := readJournal(j.ID)
	if err != nil || saved.Draft != prefix || len(saved.Messages) != 0 {
		t.Fatal("missing durable partial response", err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	rows := bytes.Split(bytes.TrimSpace(raw), []byte{'\n'})
	var draft eventRecord
	if err := json.Unmarshal(rows[len(rows)-1], &draft); err != nil || len(draft.Events) != 1 || draft.Events[0].Type != "assistant.delta" {
		t.Fatal("draft commit also rewrote metadata", err)
	}
	size := j.cursor.Offset
	j.Messages = append(j.Messages, conversation.Message{Role: "assistant", Text: prefix + " tail"})
	if err := saveJournal(&j); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(log)
	if bytes.Contains(data[size:], []byte("already-streamed")) {
		t.Fatal("final event duplicated the draft")
	}
	saved, err = readJournal(j.ID)
	if err != nil || saved.Draft != "" || len(saved.Messages) != 1 || saved.Messages[0].Text != prefix+" tail" {
		t.Fatal("unmerged draft", err)
	}
}
