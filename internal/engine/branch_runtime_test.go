package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"
)

func TestSubsessionReportSnapshotAcrossForkAndRestart(t *testing.T) {
	ws := testWorkspace(t)
	parent := openTestChat(t, ws, "", nil)
	ctx := t.Context()
	var calls int
	setModel := func(c *Client) *string {
		prompt := new(string)
		c.complete = func(_ context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
			calls++
			var body strings.Builder
			for _, m := range req.Messages {
				body.WriteString(m.Text)
				body.WriteByte('\n')
			}
			*prompt = body.String()
			return conversation.Reply{Text: "fixture answer"}, nil
		}
		return prompt
	}
	parentPrompt := setModel(parent)
	if err := parent.Prompt(ctx, "origin-A", nil); err != nil {
		t.Fatal(err)
	}
	first, err := parent.CreateSubsession("First")
	if err != nil {
		t.Fatal(err)
	}
	child := openTestChat(t, ws, first.ID, nil)
	setModel(child)
	if err := child.Prompt(ctx, "private-C", nil); err != nil {
		t.Fatal(err)
	}
	report := func(text string) {
		t.Helper()
		if _, err := PublishBranchReport(ws, first.ID, NewBranchReportID(), BranchWaiting, text); err != nil {
			t.Fatal(err)
		}
	}
	report("published-D")
	second, err := parent.CreateSubsession("Sibling")
	if err != nil {
		t.Fatal(err)
	}
	report("later-E")
	if calls != 2 || parent.HasPendingReports() {
		t.Fatal("management operation started or queued a model turn", calls)
	}
	if err := parent.Prompt(ctx, "later-B", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(*parentPrompt, "published-D") || !strings.Contains(*parentPrompt, "later-E") || strings.Contains(*parentPrompt, "private-C") {
		t.Fatal(*parentPrompt)
	}
	child.Close()
	if err := DeleteSession(first.ID, ws); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		sibling := openTestChat(t, ws, second.ID, nil)
		got := setModel(sibling)
		if err := sibling.Prompt(ctx, "continue", nil); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(*got, "origin-A") || strings.Count(*got, "published-D") != 1 || strings.Contains(*got, "private-C") || strings.Contains(*got, "later-E") || strings.Contains(*got, "later-B") {
			t.Fatal(*got)
		}
		if i == 1 {
			copy, err := sibling.Fork()
			if err != nil || copy.Branch != nil {
				t.Fatal("ordinary fork joined the tree", copy, err)
			}
		}
		sibling.Close()
	}
}

func TestSubsessionNativeReportDeliveryAfterInterruptedHandoff(t *testing.T) {
	for _, delivery := range []string{"persisted", "absent", "ambiguous", "rejected before send"} {
		t.Run(delivery, func(t *testing.T) {
			ws := testWorkspace(t)
			t.Setenv("DFX_CLAUDE_NATIVE", "1")
			cfg := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", cfg)
			c, err := Open(t.Context(), "claude", ws, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			prev, input := nativeUUID(), nativeUUID()
			r := BranchReport{ID: makeID(), SourceID: makeID(), SourceName: "child", Text: "persisted report", Status: BranchCompleted}
			c.j.InheritedReports = []BranchReport{r}
			c.j.Native.LastMessageID = prev
			c.j.Messages = []conversation.Message{{Role: "assistant", NativeMessageID: prev, Text: "done"}}
			if err := saveJournal(&c.j); err != nil {
				t.Fatal(err)
			}
			if delivery == "rejected before send" {
				p := &nativeRuntime{done: make(chan struct{})}
				close(p.done)
				if err := c.sendNativeMessage(t.Context(), p, conversation.Message{Role: "user", Text: "first"}, "user", nil); err == nil {
					t.Fatal("dead transport accepted input")
				}
			} else {
				c.j.Native.PendingInputs = []string{input}
				if err := c.add(conversation.Message{Role: "user", Text: "first", NativeBefore: prev, NativeMessageID: input, ReportIDs: []string{r.ID}}); err != nil {
					t.Fatal(err)
				}
				dir := filepath.Join(cfg, "projects", "workspace")
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				var rows strings.Builder
				write := func(role, uuid string) {
					t.Helper()
					if err := json.NewEncoder(&rows).Encode(map[string]string{"type": role, "uuid": uuid, "sessionId": c.j.Native.SessionID}); err != nil {
						t.Fatal(err)
					}
				}
				write("assistant", prev)
				if delivery == "persisted" {
					write("user", input)
				} else if delivery == "ambiguous" {
					write("assistant", nativeUUID())
				}
				if err := os.WriteFile(filepath.Join(dir, c.j.Native.SessionID+".jsonl"), []byte(rows.String()), 0600); err != nil {
					t.Fatal(err)
				}
			}
			id := c.ID
			c.Close()
			c, err = Open(t.Context(), "claude", ws, id, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			m := conversation.Message{Role: "user", Text: "next"}
			note, err := c.attachBranchReports(&m)
			if delivery == "ambiguous" {
				if err == nil || !strings.Contains(err.Error(), "uncertain") || len(c.j.Native.PendingInputs) != 1 {
					t.Fatal("an ambiguous receipt was changed", err)
				}
				return
			}
			want := delivery != "persisted"
			if err != nil || len(c.j.Native.PendingInputs) != 0 || strings.Contains(note, "persisted report") != want || (len(m.ReportIDs) == 1) != want {
				t.Fatal(delivery, "receipt", c.j.Native.PendingInputs, m.ReportIDs, note, err)
			}
		})
	}
}

func TestNativeSubsessionRetainsCompletedCursorAndCarriesOnlyNewReports(t *testing.T) {
	ws := testWorkspace(t)
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	t.Setenv("HOME", t.TempDir())
	parent, err := Open(t.Context(), "claude", ws, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	complete := nativeUUID()
	var requests atomic.Int32
	install := func(c *Client) chan providers.NativeInput {
		seen := make(chan providers.NativeInput, 8)
		c.nativeRun = func(ctx context.Context, o providers.NativeOptions, in <-chan providers.NativeInput, emit func(providers.NativeEvent) error) error {
			if err := emit(providers.NativeEvent{Kind: "init", SessionID: o.SessionID}); err != nil {
				return err
			}
			for item := range in {
				requests.Add(1)
				seen <- item
				if err := emit(providers.NativeEvent{Kind: "user", MessageID: item.ID}); err != nil {
					return err
				}
				if item.Text == "interrupted-B" {
					if err := emit(providers.NativeEvent{Kind: "assistant", MessageID: nativeUUID(), Text: "partial reply", Reply: conversation.Reply{Calls: []conversation.Call{{ID: "tool-B", Name: "Read"}}}}); err != nil {
						return err
					}
					return context.Canceled
				}
				if err := emit(providers.NativeEvent{Kind: "assistant", MessageID: complete, Text: "completed answer"}); err != nil {
					return err
				}
				if err := emit(providers.NativeEvent{Kind: "result", Text: "completed answer"}); err != nil {
					return err
				}
			}
			return nil
		}
		return seen
	}
	install(parent)
	if err := parent.Prompt(t.Context(), "completed-A", nil); err != nil {
		t.Fatal(err)
	}
	forks := 0
	fork := func(_ context.Context, dir, session, cursor string) (string, error) {
		forks++
		if dir != ws || session != parent.j.Native.SessionID || cursor != complete {
			t.Fatalf("fork got wrong parent boundary %q %q %q", dir, session, cursor)
		}
		return nativeUUID(), nil
	}
	first, err := parent.createSubsession("write report", fork)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PublishBranchReport(ws, first.ID, NewBranchReportID(), BranchOpen, "unique-report-D"); err != nil {
		t.Fatal(err)
	}
	if err := parent.Prompt(t.Context(), "interrupted-B", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	sibling, err := parent.createSubsession("inspect", fork)
	if err != nil {
		t.Fatal(err)
	}
	j, err := readJournal(sibling.ID)
	if err != nil || len(j.Messages) != 2 || j.Messages[0].Text != "completed-A" || len(j.Usage) != 0 || j.Native.SessionID == parent.j.Native.SessionID || j.Native.LastMessageID != complete {
		t.Fatalf("failed to fork only through completed A: %+v, %v", j.Summary, err)
	}
	if forks != 2 || requests.Load() != 2 {
		t.Fatalf("want two provider forks without additional inference, got %d forks and %d inference inputs", forks, requests.Load())
	}
	for _, prompt := range []string{"child-first", "child-next"} {
		c, err := Open(t.Context(), "claude", ws, sibling.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		seen := install(c)
		err = c.Prompt(t.Context(), prompt, nil)
		c.Close()
		if err != nil {
			t.Fatal(err)
		}
		item := <-seen
		contents := strings.Join(item.Context, "\n")
		if item.Text != prompt || strings.Contains(contents, "completed-A") || strings.Contains(contents, "interrupted-B") || (prompt == "child-first") != strings.Contains(contents, "unique-report-D") {
			t.Fatalf("unexpected payload after fork/resume: %+v", item)
		}
	}
}

func TestSubsessionBoundaryInOldNativeJournal(t *testing.T) {
	ws := testWorkspace(t)
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	c, err := Open(t.Context(), "claude", ws, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.j.CompletedTurn = nil // Existing native journals predate the completion marker.
	events := []providers.NativeEvent{
		{Kind: "assistant", MessageID: nativeUUID(), Text: "completed answer"},
		{Kind: "result", Text: "done"},
		{Kind: "assistant", MessageID: nativeUUID(), Text: "interrupted assistant text"},
	}
	for _, e := range events {
		if err := c.recordNativeEvent(t.Context(), &nativeTurnState{}, e, false); err != nil {
			t.Fatal(err)
		}
	}
	b, err := c.j.branchPoint()
	if err != nil || b.Messages != 1 || b.NativeCursor != events[0].MessageID {
		t.Fatal("an old partial assistant response concealed the last completed result", b, err)
	}
}
