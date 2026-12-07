package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestCompactionDuringOneSteeredTurn(t *testing.T) {
	dir := testWorkspace(t)
	want := "ORIGINAL TASK"
	q := new(SteeringQueue)
	c := openTestChat(t, dir, "", func(ev Event) {
		if ev.Kind == "tool" && ev.ToolID == "1" && ev.Status == "finished" {
			if err := q.Enqueue("USER CORRECTION", nil); err != nil {
				t.Fatal(err)
			}
		}
	})
	data := strings.Repeat("data", 8<<10)
	if err := os.WriteFile(filepath.Join(dir, "large"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	steps := 0
	c.complete = func(_ context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
		if req.System == summaryPrompt {
			for _, m := range req.Messages {
				if strings.Contains(m.Text, "opaque-secret") {
					t.Fatal("encrypted state in summary prompt")
				}
			}
			return conversation.Reply{Text: "Read large."}, nil
		}
		steps++
		if steps <= 2 {
			r := conversation.Reply{Calls: []conversation.Call{{ID: fmt.Sprint(steps), Name: "read_file", Arguments: []byte(`{"path":"large","offset":0}`)}}, ProviderReplay: &conversation.ProviderReplay{Parts: []conversation.ReplayPart{{EncryptedContent: "opaque-secret"}}}}
			if steps == 2 {
				r.ContextWindow = 65536
				r.InputTokens = 64000
			}
			return r, nil
		}
		if c.j.Checkpoint == nil || !c.j.Checkpoint.WithinTurn {
			t.Fatal("no within-turn checkpoint")
		}
		var task, correction, notes, recall bool
		for _, t := range req.Tools {
			if t.Name == "read_tool_result" {
				recall = true
			}
		}
		for _, m := range req.Messages {
			task = task || (m.Text == want && len(m.Images) == 1)
			correction = correction || (m.Steering && strings.Contains(m.Text, "USER CORRECTION"))
			notes = notes || strings.Contains(m.Text, "Read large.")
		}
		last := req.Messages[len(req.Messages)-1]
		if !task || !correction || !notes || !recall || last.Role != "tool" || last.Text != data || last.CallID != "2" || req.Messages[len(req.Messages)-2].Calls[0].ID != "2" {
			t.Fatalf("lost active context: task=%v steering=%v notes=%v recall=%v last=%s", task, correction, notes, recall, last.CallID)
		}
		return conversation.Reply{Text: "finished"}, nil
	}
	if err := c.PromptWithSteering(context.Background(), want, []Image{{Data: "YQ==", MIME: "image/png"}}, q); err != nil {
		t.Fatal(err)
	}
	if steps != 3 || len(c.j.Messages) != 7 || c.j.Messages[2].Text != data {
		t.Fatal("original single turn not preserved")
	}
	id := c.ID
	c.Close()
	j, err := readJournal(id)
	if err != nil || j.savedCheckpoint().Through == 0 {
		t.Fatalf("checkpoint lost on disk: %v", err)
	}
}

func TestTypedInputLimitRebuildsOnce(t *testing.T) {
	for _, succeeds := range []bool{false, true} {
		t.Run(fmt.Sprint(succeeds), func(t *testing.T) {
			c := openTestChat(t, testWorkspace(t), "", nil)
			c.j.Messages = []conversation.Message{{Role: "user", Text: "old"}, {Role: "assistant", Text: strings.Repeat("old answer ", 1500)}}
			var sent []requestSize
			c.complete = func(_ context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
				if req.System == summaryPrompt {
					return conversation.Reply{Text: "Old conversation."}, nil
				}
				sent = append(sent, estimateRequest(req))
				if len(sent) == 2 && succeeds {
					return conversation.Reply{Text: "done"}, nil
				}
				return conversation.Reply{}, &conversation.ContextLimitError{Message: "context_length_exceeded"}
			}
			err := c.Prompt(context.Background(), "new", nil)
			if (err == nil) != succeeds || len(sent) != 2 || sent[1].tokens() >= sent[0].tokens() {
				t.Fatalf("err=%v, requests=%+v", err, sent)
			}
		})
	}
}

func TestRecoveryNeverBlindlyResendsFailures(t *testing.T) {
	for _, failure := range []error{errors.New("timeout"), errors.New("HTTP 429"), &conversation.IncompleteError{Reason: "content_filter"}, &conversation.ContextLimitError{Message: "context_length_exceeded"}} {
		t.Run(failure.Error(), func(t *testing.T) {
			c := openTestChat(t, testWorkspace(t), "", nil)
			n := 0
			c.complete = func(context.Context, conversation.Request, func(string)) (conversation.Reply, error) {
				n++
				return conversation.Reply{}, failure
			}
			if err := c.Prompt(context.Background(), "indivisible new prompt", nil); !errors.Is(err, failure) || n != 1 {
				t.Fatalf("err=%v requests=%d", err, n)
			}
		})
	}
}

func TestOutputLimitContinuesTextAndDiscardsCalls(t *testing.T) {
	c := openTestChat(t, testWorkspace(t), "", nil)
	n := 0
	cut := &conversation.IncompleteError{Reason: "max_output_tokens"}
	c.complete = func(_ context.Context, req conversation.Request, chunk func(string)) (conversation.Reply, error) {
		n++
		if n == 2 {
			if len(req.Messages) != 3 || req.Messages[1].Text != "partial answer" || !req.Messages[2].Recovery || len(req.Messages[1].Calls) != 0 {
				t.Fatal("continuation lost text or forwarded unconfirmed calls")
			}
		}
		chunk("partial answer")
		return conversation.Reply{Calls: []conversation.Call{{ID: "cut", Name: "write_file", Arguments: []byte(`{"path":"unexpected","content":"bad"}`)}}}, cut
	}
	if err := c.Prompt(context.Background(), "do work", nil); !errors.Is(err, cut) || n != 2 {
		t.Fatalf("err=%v attempts=%d", err, n)
	}
	for _, m := range c.j.Messages {
		if m.Role == "tool" || len(m.Calls) > 0 {
			t.Fatal("unconfirmed call entered journal")
		}
	}
}

func TestRequestEstimateAndScopedExcerpt(t *testing.T) {
	rules := []conversation.ScopedRule{{Scope: "sub", Body: strings.Repeat("keep me", 100)}}
	j := journal{Messages: []conversation.Message{{Role: "user", Text: "x"}, {Role: "tool", Text: strings.Repeat("x", 1000), ScopedRules: rules, SavedOutput: strings.Repeat("s", 20000)}}}
	req := conversation.Request{System: strings.Repeat("i", 5000), Tools: []conversation.Tool{{InputSchema: []byte(strings.Repeat("s", 1000))}}, Messages: j.modelHistory()}
	if got := estimateRequest(req).textBytes; got < 7000 || got > 10000 {
		t.Fatalf("wrong model input size %d", got)
	}
	if !j.excerptToolResults(&req, 100) || !strings.Contains(req.Messages[1].Text, rules[0].Body) || !strings.Contains(req.Messages[1].Text, "handle T2") || len(j.Messages[1].Text) != 1000 {
		t.Fatal("projection cut rules, lost handle, or changed original result")
	}
}

func TestContextLimitDiscardsOnlyReplayActuallySent(t *testing.T) {
	for _, onWire := range []bool{false, true} {
		t.Run(fmt.Sprint(onWire), func(t *testing.T) {
			c := openTestChat(t, testWorkspace(t), "", nil)
			const n = 300 << 10
			full := &conversation.ProviderReplay{Provider: "codex", Model: "demo", Prefix: "old-prefix", Parts: []conversation.ReplayPart{{Type: "reasoning", EncryptedContent: strings.Repeat("x", n)}, {Type: "function_call", ID: "one"}}}
			steps := 0
			c.complete = func(_ context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
				steps++
				switch steps {
				case 1:
					return conversation.Reply{Calls: []conversation.Call{{ID: "one", Name: "glob_files", Arguments: []byte(`{"pattern":"*.txt"}`)}}, ProviderReplay: full}, nil
				case 2:
					e := &conversation.ContextLimitError{Message: "context_length_exceeded"}
					if onWire {
						e.ReplayBytes = n
					}
					return conversation.Reply{}, e
				case 3:
					m := req.Messages
					if len(m) != 3 || m[1].ProviderReplay.Prefix != "" || m[1].Calls[0].ID != "one" || m[2].CallID != "one" {
						t.Fatal("repack damaged the retained tool exchange")
					}
					return conversation.Reply{Text: "done", ProviderReplay: &conversation.ProviderReplay{Provider: "codex", Model: "demo", Prefix: "new-prefix"}}, nil
				}
				t.Fatal("extra retry")
				return conversation.Reply{}, nil
			}
			err := c.Prompt(context.Background(), "look", nil)
			if (err == nil) != onWire || c.j.Messages[1].ProviderReplay.Prefix != "old-prefix" {
				t.Fatal(steps, err)
			}
			if onWire {
				j, e := readJournal(c.ID)
				if e != nil {
					t.Fatal(e)
				}
				visible := j.modelHistory()
				if len(visible) != 4 || visible[1].ProviderReplay.Prefix != "" || visible[3].ProviderReplay.Prefix != "new-prefix" || len(j.Messages[1].ProviderReplay.Parts[0].EncryptedContent) != n {
					t.Fatal("replay boundary lost on resume")
				}
			} else if steps != 2 || c.j.ReplayOmittedThrough != 0 {
				t.Fatal("resent identical wire input")
			}
		})
	}
}
