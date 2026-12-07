package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"deltafx/internal/conversation"
	"deltafx/internal/hooks"
)

func TestSteeringInterruptsStreamingAndReplaysOnce(t *testing.T) {
	dir := testWorkspace(t)
	queue := &SteeringQueue{}
	entered := make(chan struct{})
	var events []Event
	var c *Client
	c = openTestChat(t, dir, "", func(e Event) {
		if e.Kind == "text" || e.Kind == "steer-applied" {
			events = append(events, e)
		}
		if e.Kind == "steer-applied" {
			j, err := readJournal(c.ID)
			if err != nil || len(j.Messages) != 3 || len(j.Messages[2].Images) != 1 {
				t.Error("follow-up was not journaled before its UI event", err)
			}
		}
	})
	chatCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	requests := 0
	c.complete = func(ctx context.Context, r conversation.Request, stream func(string)) (conversation.Reply, error) {
		requests++
		if requests == 1 {
			stream("partial")
			close(entered)
			<-ctx.Done()
			return conversation.Reply{}, ctx.Err()
		}
		if len(r.Messages) != 3 || r.Messages[1].Text != "partial" || !strings.HasSuffix(r.Messages[2].Text, "use this image\n</user_steering>") || len(r.Messages[2].Images) != 1 {
			return conversation.Reply{}, errors.New("incorrect next request")
		}
		if user := c.reviewTurn(ctx).user; !strings.HasPrefix(user, "initial") || !strings.HasSuffix(user, "use this image") {
			return conversation.Reply{}, errors.New("reviewer missing typed instructions")
		}
		return conversation.Reply{Text: "updated answer"}, nil
	}
	done := make(chan error, 1)
	go func() { done <- c.PromptWithSteering(chatCtx, "initial", nil, queue) }()
	select {
	case <-entered:
	case <-chatCtx.Done():
		t.Fatal("model request did not start")
	}
	if err := queue.Enqueue("use this image", []Image{{Data: "YQ==", MIME: "image/png"}}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if requests != 2 || len(events) != 3 || events[0].MessageID != "1" || events[1].MessageID != "2" || events[1].Text != "use this image  [1 image(s)]" || events[2].MessageID != "3" {
		t.Fatal(events)
	}
	if len(queue.CloseAndDrain()) != 0 || queue.Enqueue("late", nil) == nil {
		t.Fatal("finished turn accepted or returned a delivered message")
	}
	var transcript []string
	err := ViewSnapshot(c.ID, dir, "codex", func(e Event) {
		if e.Kind == "text" || e.Kind == "user" {
			transcript = append(transcript, e.Text)
		}
	})
	if err != nil || !slices.Equal(transcript, []string{"initial", "partial", "use this image  [1 image(s)]", "updated answer"}) {
		t.Fatal(transcript, err)
	}
}

func TestSteeringHookFixture(t *testing.T) {
	if os.Getenv("DFX_STEERING_HOOK_TEST") == "" {
		return
	}
	var in struct{ Prompt string }
	if json.NewDecoder(os.Stdin).Decode(&in) != nil {
		os.Exit(1)
	}
	if in.Prompt == "blocked update" {
		fmt.Print(`{"decision":"block","reason":"fixture declined update"}`)
	} else {
		fmt.Print(`{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","updatedPrompt":"rewritten for model"}}`)
	}
	os.Exit(0)
}

func TestBlockedSteeringReturnsRemainingDrafts(t *testing.T) {
	dir := testWorkspace(t)
	t.Setenv("DFX_STEERING_HOOK_TEST", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	entries := []any{map[string]any{"hooks": []any{map[string]any{
		"type": "command", "command": []string{exe, "-test.run=^TestSteeringHookFixture$"}, "on_failure": "block",
	}}}}
	data, err := json.Marshal(map[string]any{"hooks": map[string]any{"UserPromptSubmit": entries}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("DFX_HOME"), "hooks.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	pending, err := hooks.Manage(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	_, token, _ := strings.Cut(pending, "/hooks trust ")
	if _, err := hooks.Manage(dir, "trust "+token); err != nil {
		t.Fatal(err)
	}
	q := &SteeringQueue{}
	for _, txt := range []string{"accepted update", "blocked update", "last update"} {
		if err := q.Enqueue(txt, nil); err != nil {
			t.Fatal(err)
		}
	}
	applied := 0
	c := openTestChat(t, dir, "", func(e Event) {
		if e.Kind == "steer-applied" {
			applied++
		}
	})
	c.complete = func(context.Context, conversation.Request, func(string)) (conversation.Reply, error) {
		t.Fatal("sent a model request after submit hook block")
		return conversation.Reply{}, nil
	}
	err = c.PromptWithSteering(t.Context(), "original", nil, q)
	if err == nil || !strings.Contains(err.Error(), "fixture declined update") {
		t.Fatal(err)
	}
	m := c.j.Messages
	if applied != 1 || len(m) != 2 || m[1].Text != "accepted update" || !m[1].Steering || m[1].ModelText == nil || *m[1].ModelText != "rewritten for model" {
		t.Fatal(m, applied)
	}
	returned := q.CloseAndDrain()
	if len(returned) != 2 || returned[0].Text != "blocked update" || returned[1].Text != "last update" {
		t.Fatal(returned)
	}
}

func TestSteeringSkipsOutstandingToolCalls(t *testing.T) {
	for _, arrival := range []string{"during proposal", "during permission", "after first tool"} {
		t.Run(arrival, func(t *testing.T) {
			dir := testWorkspace(t)
			queue := &SteeringQueue{}
			var c *Client
			steer := func() {
				if err := queue.Enqueue("stop writing", nil); err != nil {
					t.Fatal(err)
				}
			}
			c = openTestChat(t, dir, "", func(e Event) {
				if e.Kind == "permission" {
					if arrival == "during permission" {
						steer()
					} else if err := c.Answer(e.RequestID, "allow"); err != nil {
						t.Error(err)
					}
				}
				if arrival == "after first tool" && e.Kind == "tool" && e.ToolID == "a" && e.Status == "finished" {
					steer()
				}
			})
			requests := 0
			c.complete = func(ctx context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
				requests++
				if requests == 1 {
					if arrival == "during proposal" {
						steer()
					}
					var calls []conversation.Call
					for _, id := range []string{"a", "b"} {
						calls = append(calls, conversation.Call{ID: id, Name: "write_file", Arguments: []byte(fmt.Sprintf(`{"path":"%s.txt","content":"x"}`, id))})
					}
					return conversation.Reply{Calls: calls}, nil
				}
				m := req.Messages
				if len(m) != 5 || m[1].Role != "assistant" || m[2].CallID != "a" || m[3].CallID != "b" || m[3].Outcome != "cancelled" || !strings.Contains(m[4].Text, "stop writing") || !m[4].Steering {
					t.Fatalf("malformed steered tool batch: %+v", m)
				}
				return conversation.Reply{Text: "stopped"}, nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := c.PromptWithSteering(ctx, "write two files", nil, queue); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"a", "b"} {
				_, err := os.Stat(filepath.Join(dir, name+".txt"))
				shouldExist := name == "a" && arrival == "after first tool"
				if (err == nil) != shouldExist || err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(name, err)
				}
			}
		})
	}
}

func TestSteeringFinalBoundaryAndReturnUndelivered(t *testing.T) {
	q := &SteeringQueue{}
	ctx, cancel := context.WithCancel(t.Context())
	c := openTestChat(t, testWorkspace(t), "", nil)
	requests := 0
	c.emit = func(e Event) {
		if e.Kind == "text" && e.Text == "first answer" {
			if err := q.Enqueue("one", nil); err != nil {
				t.Error(err)
			}
			if err := q.Enqueue("two", nil); err != nil {
				t.Error(err)
			}
		}
	}
	c.complete = func(context.Context, conversation.Request, func(string)) (conversation.Reply, error) {
		requests++
		if requests == 1 {
			return conversation.Reply{Text: "first answer"}, nil
		}
		if err := q.Enqueue("restore draft", nil); err != nil {
			t.Error(err)
		}
		cancel()
		return conversation.Reply{}, context.Canceled
	}
	defer cancel()
	if err := c.PromptWithSteering(ctx, "initial", nil, q); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got := q.CloseAndDrain(); len(got) != 1 || got[0].Text != "restore draft" || q.Enqueue("closed", nil) == nil {
		t.Fatal(got)
	}
	m := c.j.Messages
	if len(m) != 4 || m[2].Text != "one" || m[3].Text != "two" {
		t.Fatal(m)
	}
}
