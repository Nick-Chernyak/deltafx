package engine

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"deltafx/internal/conversation"
)

const askTwo = `{"questions":[{"question":"Which view?","options":[{"label":"List"},{"label":"Grid","description":"Two columns"}]},{"question":"Colour?","options":[{"label":"Red"},{"label":"Blue"}]}]}`

func TestAskQuestionsRoundTripThroughReadOnlyHarness(t *testing.T) {
	var c *Client
	seen := false
	c = openTestChat(t, testWorkspace(t), "", func(e Event) {
		if e.Kind != "question" {
			return
		}
		seen = true
		if e.Questions[0].Options[1].Description != "Two columns" {
			t.Fatal(e)
		}
		if err := c.Answer(e.RequestID, `["one answer"]`); err == nil {
			t.Fatal("accepted incomplete batch")
		}
		if err := c.Answer(e.RequestID, `["Grid","custom value"]`); err != nil {
			t.Fatal(err)
		}
		if err := c.Answer(e.RequestID, `["Grid","custom value"]`); err == nil {
			t.Fatal("accepted stale answer")
		}
	})
	if _, err := c.Configure(context.Background(), "mode", "read-only"); err != nil {
		t.Fatal(err)
	}
	c.complete = func(_ context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
		last := r.Messages[len(r.Messages)-1]
		if last.Role == "user" {
			advertised := false
			for _, tool := range r.Tools {
				if tool.Name == "ask_user_question" {
					advertised = json.Valid(tool.InputSchema)
				}
			}
			if !advertised {
				t.Fatal("question tool missing from read-only model request")
			}
			return conversation.Reply{Calls: []conversation.Call{{ID: "q", Name: "ask_user_question", Arguments: []byte(askTwo)}}}, nil
		}
		if last.Role != "tool" || last.Text != `[{"question":"Which view?","answer":"Grid"},{"question":"Colour?","answer":"custom value"}]` {
			t.Fatal(last)
		}
		return conversation.Reply{Text: "Grid and custom value"}, nil
	}
	if err := c.Prompt(context.Background(), "Ask me", nil); err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Fatal("UI did not receive questions")
	}
}

func TestQuestionToolRejectsInvalidBatchesAndCanCancel(t *testing.T) {
	for _, bad := range []string{`{"questions":[]}`, `{"questions":[{"question":"X","options":[{"label":"One"}]}]}`, `{"permission_request_id":"x","questions":[]}`, `{"questions":[{"question":"X","options":[{"label":"A"},{"label":" "}]}]}`} {
		if _, err := parseQuestions([]byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	var c *Client
	c = openTestChat(t, testWorkspace(t), "", func(e Event) {
		if e.Kind == "question" {
			if err := c.Answer(e.RequestID, ""); err != nil {
				t.Fatal(err)
			}
		}
	})
	call := conversation.Call{ID: "q", Name: "ask_user_question", Arguments: []byte(askTwo)}
	out, err := c.askQuestions(context.Background(), call)
	if err != nil || !strings.Contains(out, "cancelled") {
		t.Fatalf("%q %v", out, err)
	}
	ctx, stop := context.WithCancel(context.Background())
	c.emit = func(Event) { stop() }
	if _, err := c.askQuestions(ctx, call); err != context.Canceled {
		t.Fatal(err)
	}
	if c.question != nil {
		t.Fatal("closed question was still active")
	}
	defer stop()
}

// Optional subscription test against synthetic user answers in a temporary project.
func TestLiveQuestion(t *testing.T) {
	provider := os.Getenv("DFX_LIVE_QUESTION")
	if provider == "" {
		t.Skip("set DFX_LIVE_QUESTION to claude or codex")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	marker := "delta-" + makeID()
	asked := false
	var answer strings.Builder
	var c *Client
	var err error
	c, err = Open(ctx, provider, testWorkspace(t), "", func(e Event) {
		switch e.Kind {
		case "question":
			asked = true
			values := make([]string, len(e.Questions))
			for i := range values {
				values[i] = marker
			}
			raw, _ := json.Marshal(values)
			if err := c.Answer(e.RequestID, string(raw)); err != nil {
				t.Fatal(err)
			}
		case "text":
			answer.WriteString(e.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Configure(ctx, "mode", "read-only"); err != nil {
		t.Fatal(err)
	}
	err = c.Prompt(ctx, "Use ask_user_question to let me pick a release name. Offer two example names. After I respond, reply with the exact release name I supplied, including a custom answer.", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !asked || !strings.Contains(answer.String(), marker) {
		t.Fatalf("expected the model to request and use the exact custom answer; asked=%v", asked)
	}
}
