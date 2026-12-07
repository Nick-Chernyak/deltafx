package providers

import (
	"errors"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestClaudePerRequestContextUsage(t *testing.T) {
	stream := `{"type":"assistant","message":{"model":"demo","usage":{"input_tokens":10,"cache_read_input_tokens":60,"cache_creation_input_tokens":30}}}
{"type":"result","subtype":"success","structured_output":{"content":"yes","calls":[]},"modelUsage":{"demo":{"contextWindow":8192}}}`
	r, err := readClaude(strings.NewReader(stream), nil)
	if err != nil || r.InputTokens != 100 || r.ContextWindow != 8192 {
		t.Fatal(r, err)
	}
	for _, tt := range []struct {
		result  string
		context bool
	}{{"prompt is too long: 100 > 90", true}, {"usage limit reached", false}} {
		_, err := readClaude(strings.NewReader(`{"type":"result","is_error":true,"result":"`+tt.result+`"}`), nil)
		var limit *conversation.ContextLimitError
		if err == nil || errors.As(err, &limit) != tt.context {
			t.Fatal(tt.result, err)
		}
	}
}

func TestConfiguredProviderContextUsage(t *testing.T) {
	for _, tt := range []struct {
		protocol, body string
		tokens         int
	}{
		{"openai-chat-completions", `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":15}}`, 15},
		{"openai-responses", `{"output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":21}}`, 21},
		{"anthropic-messages", `{"content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":3,"cache_read_input_tokens":10,"cache_creation_input_tokens":5}}`, 18},
	} {
		r, err := protocolReply(tt.protocol, []byte(tt.body))
		if err != nil || r.InputTokens != tt.tokens {
			t.Fatal(tt.protocol, r, err)
		}
	}
}

func TestConfiguredTruncatedReplyNeverReturnsToolCalls(t *testing.T) {
	for _, tt := range []struct{ protocol, body string }{
		{"openai-chat-completions", `{"choices":[{"finish_reason":"length","message":{"content":"half","tool_calls":[{"id":"c","function":{"name":"write","arguments":"{}"}}]}}]}`},
		{"openai-responses", `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","content":[{"type":"output_text","text":"half"}]},{"type":"function_call","call_id":"c","name":"write","arguments":"{}"}]}`},
		{"anthropic-messages", `{"stop_reason":"max_tokens","content":[{"type":"text","text":"half"},{"type":"tool_use","id":"c","name":"write","input":{}}]}`},
	} {
		r, err := protocolReply(tt.protocol, []byte(tt.body))
		var cut *conversation.IncompleteError
		if !errors.As(err, &cut) || cut.Reason != "max_output_tokens" || r.Text != "half" || len(r.Calls) != 0 {
			t.Fatal(tt.protocol, r, err)
		}
	}
}
