package providers

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestCodexUsageCompleteCutAndFailure(t *testing.T) {
	const metrics = `"model":"demo","usage":{"input_tokens":120,"output_tokens":15,"input_tokens_details":{"cached_tokens":100,"cache_write_tokens":0},"output_tokens_details":{"reasoning_tokens":8}}`
	for _, tt := range []struct {
		event, extra string
		failure      bool
	}{
		{"response.completed", `"output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]`, false},
		{"response.incomplete", `"incomplete_details":{"reason":"max_output_tokens"}`, true},
		{"response.failed", `"error":{"code":"other"}`, true},
	} {
		t.Run(tt.event, func(t *testing.T) {
			reply, err := readCodex(strings.NewReader(`data: {"type":"`+tt.event+`","response":{`+metrics+","+tt.extra+"}}"), nil)
			if (err != nil) != tt.failure || reply.InputTokens != 120 {
				t.Fatal(err, reply.InputTokens)
			}
			u := reply.Usage
			if u.Input == nil || *u.Input != 120 || u.Output == nil || *u.Output != 15 || u.CacheRead == nil || *u.CacheRead != 100 || u.CacheWrite == nil || *u.CacheWrite != 0 || u.Reasoning == nil || *u.Reasoning != 8 {
				t.Fatal(u)
			}
		})
	}
}

func TestClaudeFinalUsageAndContextAreIndependent(t *testing.T) {
	rows := []string{
		`{"type":"assistant","message":{"model":"demo","usage":{"input_tokens":10,"cache_read_input_tokens":20,"output_tokens":2}}}`,
		`{"type":"assistant","message":{"model":"demo","usage":{"input_tokens":1,"cache_read_input_tokens":30,"output_tokens":1}}}`,
		`{"type":"result","subtype":"success","usage":{"input_tokens":11,"output_tokens":3,"cache_read_input_tokens":50,"cache_creation_input_tokens":0},"structured_output":{"content":"yes","calls":[]}}`,
	}
	r, err := readClaude(strings.NewReader(strings.Join(rows, "\n")), nil)
	if err != nil || r.InputTokens != 31 || r.Usage.Input == nil || *r.Usage.Input != 61 || *r.Usage.Output != 3 || *r.Usage.CacheRead != 50 || *r.Usage.CacheWrite != 0 || r.Usage.Reasoning != nil {
		t.Fatal(r, err)
	}
}

func TestModUsageOnCutAndAbsentValues(t *testing.T) {
	r, err := protocolReply("openai-chat-completions", json.RawMessage(`{"usage":{"prompt_tokens":10,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens":12,"completion_tokens_details":{"reasoning_tokens":8}},"choices":[{"finish_reason":"length","message":{"content":"x"}}]}`))
	var cut *conversation.IncompleteError
	if !errors.As(err, &cut) || r.Usage.Input == nil || *r.Usage.Input != 10 || *r.Usage.CacheRead != 0 || r.Usage.CacheWrite != nil || *r.Usage.Output != 12 || *r.Usage.Reasoning != 8 {
		t.Fatal(r, err)
	}
	r, err = protocolReply("openai-responses", json.RawMessage(`{"output":[{"type":"message","content":[{"type":"output_text","text":"x"}]}]}`))
	if err != nil || r.Usage != (conversation.TokenUsage{}) {
		t.Fatal(r, err)
	}
}

func TestClaudeErrorKeepsReportedUsage(t *testing.T) {
	stream := `{"type":"result","subtype":"error","is_error":true,"usage":{"input_tokens":11,"output_tokens":0,"cache_creation_input_tokens":3},"result":"could not complete"}`
	r, err := readClaude(strings.NewReader(stream), nil)
	if err == nil || r.Usage.Input == nil || *r.Usage.Input != 14 || r.Usage.Output == nil || *r.Usage.Output != 0 || r.Usage.CacheRead != nil {
		t.Fatal(r, err)
	}
}

func TestHostedCodexSearchReportsTokens(t *testing.T) {
	stream := `data: {"type":"response.completed","response":{"model":"demo","usage":{"input_tokens":7,"input_tokens_details":{"cached_tokens":0},"output_tokens":4},"output":[{"type":"web_search_call","status":"completed","action":{"sources":[{"url":"https://go.dev"}]}}]}}`
	var r conversation.Reply
	results, err := readCodexSearch(strings.NewReader(stream), &r)
	if err != nil || len(results) != 1 || r.Model != "demo" || r.Usage.Input == nil || *r.Usage.Input != 7 || r.Usage.Output == nil || *r.Usage.Output != 4 || r.Usage.CacheRead == nil || *r.Usage.CacheRead != 0 {
		t.Fatal(r, err)
	}
}
