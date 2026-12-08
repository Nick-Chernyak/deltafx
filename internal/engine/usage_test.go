package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestStatsNativeUsageGroupsModelStepsAndAuxiliaryCalls(t *testing.T) {
	first, second := 3, 5
	text := usageStats([]usageRecord{{Native: true, Steps: &first}, {Native: true, Steps: &second}, {Native: true}, {Purpose: "review"}})
	if !strings.Contains(text, "3 Claude results · 8 reported native steps · results missing step counts 1 · auxiliary calls 1") {
		t.Fatal(text)
	}
}

func TestUsageAcrossResumeAndFork(t *testing.T) {
	dir := testWorkspace(t)
	c := openTestChat(t, dir, "", nil)
	ctx := context.Background()
	step := 0
	c.complete = func(context.Context, conversation.Request, func(string)) (conversation.Reply, error) {
		step++
		n, zero := int64(100), int64(0)
		switch step {
		case 1:
			return conversation.Reply{Model: "example", Effort: "high", Usage: conversation.TokenUsage{Input: &n, CacheRead: &zero}, Text: "yes"}, nil
		case 2:
			return conversation.Reply{}, errors.New("offline")
		default:
			t.Fatal("unexpected provider attempt")
		}
		return conversation.Reply{}, nil
	}
	if err := c.Prompt(ctx, "one", nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Prompt(ctx, "two", nil); err == nil {
		t.Fatal("missing failure")
	}
	want := c.Stats()
	for _, part := range []string{"2 model calls", "input 100 (1/2 calls reported)", "output unknown", "Cache read 0 (1/2 calls reported)"} {
		if !strings.Contains(want, part) {
			t.Fatalf("missing %q in %s", part, want)
		}
	}
	id := c.ID
	c.Close()
	d := openTestChat(t, dir, id, nil)
	if len(d.j.Usage) != 2 || d.j.Usage[0].Effort != "high" || d.j.Usage[0].Purpose != "turn" || d.j.Usage[1].Outcome != "failed" || d.j.Usage[1].Input != nil {
		t.Fatal(d.j.Usage)
	}
	if !strings.Contains(d.Stats(), "input 100 (1/2 calls reported)") {
		t.Fatal(d.Stats())
	}
	fork, err := d.Fork()
	if err != nil {
		t.Fatal(err)
	}
	j, err := readJournal(fork.ID)
	if err != nil || len(j.Messages) == 0 || len(j.Usage) != 0 {
		t.Fatal("fork accounting", err)
	}
	u, err := ReadChatUsage(fork.ID, dir, "codex")
	if err != nil || u.Records != 0 || u.Input.Reports != 0 {
		t.Fatal("fork usage contains source calls", u, err)
	}
}

func TestReadChatUsageAcrossSnapshotAndConcurrentAppend(t *testing.T) {
	ws := testWorkspace(t)
	j := journal{Version: 1, Summary: Summary{ID: makeID(), Provider: "claude", Workspace: ws, Model: "opus"}, Native: newNativeSession()}
	// A tab in another dfx instance owns the writer lease.
	lock, err := lockJournal(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	in, zero := int64(120), int64(0)
	steps := 2
	j.Usage = []usageRecord{{Native: true, Steps: &steps, TokenUsage: conversation.TokenUsage{Input: &in, Output: &zero, CacheWrite: &zero}}}
	body := []byte("saved image")
	j.Messages = []conversation.Message{{Role: "user", Images: []Image{{MIME: "image/png", Data: base64.StdEncoding.EncodeToString(body)}}}}
	if err := saveJournal(&j); err != nil {
		t.Fatal(err)
	}
	dir, err := sessionDir(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeEventSnapshot(dir, j.cursor); err != nil {
		t.Fatal(err)
	}
	j.Usage = append(j.Usage, usageRecord{Native: true, NativeMainLoopOnly: true}, usageRecord{Purpose: "review", TokenUsage: conversation.TokenUsage{Input: &in}})
	if err := saveJournal(&j); err != nil {
		t.Fatal(err)
	}
	// No attachment is needed to show usage. The final unterminated record
	// simulates inspecting a live chat halfway through its next write.
	if err := os.Remove(filepath.Join(dir, "blobs", contentDigest(body))); err != nil {
		t.Fatal(err)
	}
	log, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = log.WriteString(`{"v":2,"seq":3`)
	if err = errors.Join(err, log.Close()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DFX_CLAUDE_NATIVE", "0") // Persisted runtime wins.
	got, err := ReadChatUsage(j.ID, ws, "claude")
	want := ChatUsage{
		Provider: "claude", Native: true, NativeSessionID: j.Native.SessionID, Model: "opus",
		Records: 3, NativeResults: 2, NativeSteps: 2, MainLoopOnly: 1, MissingSteps: 1, Calls: 1, ReviewCalls: 1,
		Input: UsageCount{Total: 240, Reports: 2}, Output: UsageCount{Reports: 1}, CacheWrite: UsageCount{Reports: 1},
	}
	if err != nil || got != want {
		t.Fatalf("read %+v, want %+v: %v", got, want, err)
	}
	if _, err := ReadChatUsage(j.ID, t.TempDir(), "claude"); err == nil {
		t.Fatal("read chat from another workspace")
	}
	if _, err := ReadChatUsage(j.ID, ws, "codex"); err == nil {
		t.Fatal("read chat from another provider")
	}
}

func TestReadChatUsageFreshAndLegacy(t *testing.T) {
	ws := testWorkspace(t)
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	u, err := ReadChatUsage("", ws, "claude")
	if err != nil || u != (ChatUsage{Provider: "claude", Native: true}) {
		t.Fatal(u, err)
	}
	entries, err := os.ReadDir(os.Getenv("DFX_HOME"))
	if err != nil || len(entries) != 0 {
		t.Fatal("opening usage created chat state", entries, err)
	}
	j := journal{Version: 1, Summary: Summary{ID: makeID(), Workspace: ws, Provider: "claude"}, Usage: []usageRecord{{Purpose: "turn"}}}
	data, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	dir, old, err := journalPaths(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(old, data, 0600); err != nil {
		t.Fatal(err)
	}
	u, err = ReadChatUsage(j.ID, ws, "claude")
	if err != nil || u != (ChatUsage{Provider: "claude", Calls: 1, Records: 1}) {
		t.Fatal(u, err)
	}
}
