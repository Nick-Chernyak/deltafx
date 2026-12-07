package engine

import (
	"os"
	"path/filepath"
	"testing"

	"deltafx/internal/conversation"
)

func TestRecoverToolCallsInProposalOrderWithoutRetry(t *testing.T) {
	ws := testWorkspace(t)
	c := openTestChat(t, ws, "", nil)
	id := c.ID
	path := filepath.Join(ws, "work.txt")
	const applied = "changed before crash"
	if err := os.WriteFile(path, []byte(applied), 0600); err != nil {
		t.Fatal(err)
	}
	calls := []conversation.Call{
		{ID: "first", Name: "read_file", Arguments: []byte(`{"path":"work.txt"}`)},
		{ID: "z-write", Name: "write_file", Arguments: []byte(`{"path":"work.txt","content":"replayed"}`)},
		{ID: "a-write", Name: "write_file", Arguments: []byte(`{"path":"work.txt","content":"replayed again"}`)},
	}
	for _, m := range []conversation.Message{
		{Role: "assistant", Calls: calls},
		{Role: "tool", CallID: "first", Name: "read_file", Text: "before crash", Outcome: "finished"},
	} {
		if err := c.add(m); err != nil {
			t.Fatal(err)
		}
	}
	c.Close()
	for attempt := 0; attempt < 2; attempt++ {
		c = openTestChat(t, ws, id, nil)
		if got := len(c.j.Messages); got != 4 {
			t.Fatalf("open %d: wanted one result per proposal, got %d messages", attempt, got)
		}
		for i, call := range calls[1:] {
			m := c.j.Messages[i+2]
			if m.Role != "tool" || m.CallID != call.ID || m.Name != call.Name || m.Outcome != "cancelled" {
				t.Fatalf("open %d: result %d = %+v", attempt, i, m)
			}
		}
		c.Close()
		if b, err := os.ReadFile(path); err != nil || string(b) != applied {
			t.Fatalf("open %d repeated file mutation: %q, %v", attempt, b, err)
		}
	}
}
