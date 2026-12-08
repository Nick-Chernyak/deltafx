package engine

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestToolboxUsesInnerPermissionAndUndo(t *testing.T) {
	dir := testWorkspace(t)
	var client *Client
	approvals := 0
	client = openTestChat(t, dir, "", func(e Event) {
		if e.Kind != "permission" {
			return
		}
		approvals++
		if !strings.Contains(e.Text, "file.txt") {
			t.Fatalf("missing inner operation in review: %s", e.Text)
		}
		if err := client.Answer(e.RequestID, "allow"); err != nil {
			t.Fatal(err)
		}
	})
	ctx := context.Background()
	call := conversation.Call{ID: "outer", Name: "toolbox", Arguments: json.RawMessage(`{"run":"write_file","arguments":{"path":"file.txt","content":"new"}}`)}
	known := map[string]bool{"write_file": true, "toolbox": true}
	client.j.Mode = "read-only"
	if _, err := client.performTool(ctx, call, known, builtins()); err == nil || approvals != 0 {
		t.Fatal("read-only toolbox execution", err, approvals)
	}
	client.j.Mode = "ask"
	if _, err := client.performTool(ctx, call, known, builtins()); err != nil || approvals != 1 {
		t.Fatal("approved toolbox execution", err, approvals)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "file.txt")); err != nil || string(b) != "new" {
		t.Fatal(string(b), err)
	}
	if len(client.j.Changes) != 1 || client.j.Changes[0].Path != "file.txt" {
		t.Fatal("inner edit was not tracked for undo")
	}
}

func TestEmptyReplyRecoversWithoutInventingAUserTurn(t *testing.T) {
	dir := testWorkspace(t)
	c := openTestChat(t, dir, "", nil)
	calls := 0
	c.complete = func(_ context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
		calls++
		if calls == 1 {
			return conversation.Reply{}, nil
		}
		last := r.Messages[len(r.Messages)-1]
		if !last.Recovery || !strings.HasPrefix(last.Text, "Your last reply had no text") {
			t.Fatalf("missing recovery: %#v", last)
		}
		return conversation.Reply{Text: "recovered"}, nil
	}
	if err := c.Prompt(context.Background(), "hello", nil); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || !strings.HasPrefix(c.Stats(), "1 user turns") {
		t.Fatal(calls, c.Stats())
	}
	id := c.ID
	c.Close()
	users := 0
	openTestChat(t, dir, id, func(e Event) {
		if e.Kind == "user" {
			users++
			if e.Text != "hello" {
				t.Fatal(e.Text)
			}
		}
	})
	if users != 1 {
		t.Fatalf("replayed %d user turns", users)
	}
}

func TestPublicFetchContentAndAddressScope(t *testing.T) {
	page := pageText("<html><script>hidden</script><h1>Title</h1><p>Hello &amp; goodbye</p></html>")
	if !strings.Contains(page, "Hello & goodbye") || !strings.Contains(page, "Title") || strings.Contains(page, "hidden") {
		t.Fatal(page)
	}
	for _, ip := range []string{"127.0.0.1", "::1", "10.2.0.1", "::ffff:192.168.1.1", "169.254.1.2", "100.64.1.2", "2001:db8::1"} {
		if publicIP(netip.MustParseAddr(ip)) {
			t.Fatal(ip)
		}
	}
	if !publicIP(netip.MustParseAddr("1.1.1.1")) {
		t.Fatal("rejected public address")
	}
	if _, err := fetchURL(context.Background(), json.RawMessage(`{"url":"http://127.0.0.1/"}`)); err == nil || !strings.Contains(err.Error(), "private or reserved") {
		t.Fatal(err)
	}
}

func TestRecallReadsStoredToolOutputAndCompactedUserRecords(t *testing.T) {
	j := journal{Messages: []conversation.Message{{Role: "user", Text: "preserve the blue marker"}, {Role: "tool", Text: "short", SavedOutput: "first\n猫 xyz\nlast"}, {Role: "user", Text: "next turn"}}, Checkpoint: &checkpoint{Through: 2, Notes: "marker"}}
	for _, tc := range []struct{ args, want string }{
		{`{"handle":"T2","start_byte":7,"byte_count":3}`, "猫"},
		{`{"handle":"T2","query":"xyz"}`, "猫 xyz"},
		{`{"search":["blue"]}`, "T1 user"},
		{`{"handle":"T1"}`, "preserve the blue marker"},
	} {
		got, err := j.recall(json.RawMessage(tc.args))
		if err != nil || !strings.Contains(got, tc.want) {
			t.Fatalf("%s: %q, %v", tc.args, got, err)
		}
	}
	if _, err := j.recall(json.RawMessage(`{"handle":"T2","start_byte":8}`)); err == nil {
		t.Fatal("accepted a split character")
	}
}

func TestNamedExternalReadRequiresPermission(t *testing.T) {
	dir := testWorkspace(t)
	outside := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(outside, []byte("named project"), 0600); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"path": outside})
	call := conversation.Call{ID: "read", Name: "read_file", Arguments: args}
	known := map[string]bool{"read_file": true}
	var c *Client
	option := "deny"
	reviews := 0
	c = openTestChat(t, dir, "", func(e Event) {
		if e.Kind == "permission" {
			reviews++
			if err := c.Answer(e.RequestID, option); err != nil {
				t.Fatal(err)
			}
		}
	})
	if _, err := c.performTool(context.Background(), call, known, nil); err == nil {
		t.Fatal("denied read ran")
	}
	option = "allow"
	got, err := c.performTool(context.Background(), call, known, nil)
	if err != nil || !strings.Contains(got.text, "1: named project") || reviews != 2 {
		t.Fatal(got, err, reviews)
	}
	c.interactive = false
	if _, err := c.performTool(context.Background(), call, known, nil); err == nil {
		t.Fatal("unreviewed external read ran")
	}
	c.j.Mode = "always"
	got, err = c.performTool(t.Context(), call, known, nil)
	if err != nil || !strings.Contains(got.text, "named project") || reviews != 2 {
		t.Fatal("always mode did not allow the parent's external read", got, err, reviews)
	}
	job := &toolJob{}
	if _, err := c.prepareTool(t.Context(), call, known, nil, nil, nil, nil, job); err != nil || job.run == nil {
		t.Fatal("could not queue read", err)
	}
	c.j.Mode = "ask"
	if _, err := job.run(t.Context()); err == nil || !strings.Contains(err.Error(), "permission changed") {
		t.Fatal("queued read retained its old permission", err)
	}
}
