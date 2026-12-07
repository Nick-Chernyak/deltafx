package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

// Inspect the exact stateless input sent on the wire without printing prompts,
// credentials or provider state. Let the real transport handle the request.
type replayObserver struct {
	base  http.RoundTripper
	count int
}

func (o *replayObserver) RoundTrip(req *http.Request) (*http.Response, error) {
	copy, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	defer copy.Close()
	var body struct{ Input []responseItem }
	if err := json.NewDecoder(io.LimitReader(copy, 32<<20)).Decode(&body); err != nil {
		return nil, err
	}
	for _, item := range body.Input {
		if item.Type == "reasoning" && item.EncryptedContent != "" {
			o.count++
		}
	}
	return o.base.RoundTrip(req)
}

func TestLiveCodexReplay(t *testing.T) {
	if os.Getenv("DFX_LIVE_CODEX_REPLAY") != "1" {
		t.Skip("set DFX_LIVE_CODEX_REPLAY=1 to run two signed-in requests")
	}
	old := codexHTTP
	client := *old
	probe := &replayObserver{base: http.DefaultTransport}
	if old.Transport != nil {
		probe.base = old.Transport
	}
	client.Transport = probe
	codexHTTP = &client
	t.Cleanup(func() { codexHTTP = old })
	req := conversation.Request{Provider: "codex", Model: "default", Effort: "high", System: "Solve the arithmetic. Answer with only the final integer.", Messages: []conversation.Message{{Role: "user", Text: "What is 217 times 139, minus 26?"}}}
	first, err := Complete(context.Background(), req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first.Text, "30137") || first.ProviderReplay == nil {
		t.Fatal("missing answer or reasoning replay in the first response")
	}
	req.Messages = append(req.Messages, conversation.Message{Role: "assistant", Text: first.Text, ProviderReplay: first.ProviderReplay}, conversation.Message{Role: "user", Text: "Add 2 to that result."})
	last, err := Complete(context.Background(), req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if probe.count == 0 || !strings.Contains(last.Text, "30139") {
		t.Fatal("the second request must carry encrypted reasoning and return the new result")
	}
	t.Logf("%s accepted a second request with %d replayed encrypted item(s)", first.Model, probe.count)
}

func TestCodexReplayAcrossStepsAndRestart(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"r","type":"reasoning","encrypted_content":"provisional"}}`,
		`data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"PRIVATE_SUMMARY"}`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"r","type":"reasoning","encrypted_content":"CIPHER","summary":[{"text":"PRIVATE_SUMMARY"}]}}`,
		`data: {"type":"response.output_item.added","output_index":1,"item":{"id":"m","type":"message","phase":"commentary"}}`,
		`data: {"type":"response.output_text.delta","output_index":1,"item_id":"m","delta":"Смотрю."}`,
		`data: {"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"f","call_id":"c","name":"read_file","arguments":""}}`,
		`data: {"type":"response.function_call_arguments.delta","item_id":"f","delta":"{\"path\":\"a\"}"}`,
		`data: {"type":"response.function_call_arguments.done","output_index":2,"arguments":"{\"path\":\"a\"}"}`,
		`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":123},"output":[{"type":"reasoning","id":"r","encrypted_content":"CIPHER"},{"type":"message","id":"m","phase":"commentary","content":[{"type":"output_text","text":"Смотрю."}]},{"type":"function_call","id":"f","name":"read_file","call_id":"c","arguments":"{\"path\":\"a\"}"},{"type":"reasoning","id":"r2","encrypted_content":"CIPHER2"},{"type":"message","phase":"final_answer","content":[{"type":"output_text","text":"Готово."}]}]}}`,
	}, "\n")
	var visible strings.Builder
	r, err := readCodex(strings.NewReader(stream), func(s string) { visible.WriteString(s) })
	if err != nil || r.ProviderReplay == nil || r.InputTokens != 123 || len(r.Calls) != 1 || r.Text != "Смотрю.\n\nГотово." || visible.String() != "Смотрю." {
		t.Fatal("unexpected output while reconciling partial and repeated events", err)
	}
	const model = "gpt-6.2-sol"
	req := conversation.Request{Provider: "codex", Model: "default", System: "system", Messages: []conversation.Message{{Role: "user", Text: "look"}}}
	var state codexRequestState
	if _, err := encodeCodexPayload(req, model, "account1", &state); err != nil {
		t.Fatal(err)
	}
	r.ProviderReplay.Provider, r.ProviderReplay.Model, r.ProviderReplay.Prefix = "codex", model, state.prefix
	saved, err := json.Marshal(conversation.Message{Role: "assistant", Text: r.Text, Calls: r.Calls, ProviderReplay: r.ProviderReplay})
	if err != nil || bytes.Contains(saved, []byte("PRIVATE_SUMMARY")) {
		t.Fatal("journal must retain only encrypted reasoning")
	}
	var restored conversation.Message
	if err := json.Unmarshal(saved, &restored); err != nil {
		t.Fatal(err)
	}
	req.Messages = append(req.Messages, restored, conversation.Message{Role: "tool", CallID: "c", Name: "read_file", Text: "file contents"})
	payload := func(req conversation.Request, account string) []byte {
		t.Helper()
		body, err := encodeCodexPayload(req, model, account, &state)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	var body struct {
		Input   []responseItem
		Include []string
	}
	data := payload(req, "account1")
	var overflow *conversation.ContextLimitError
	if !errors.As(state.annotateOverflow(codexContextError("context_length_exceeded")), &overflow) || overflow.ReplayBytes != len("CIPHERCIPHER2") {
		t.Fatal("wire replay size missing from context overflow")
	}
	if err := json.Unmarshal(data, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Include) != 1 || body.Include[0] != "reasoning.encrypted_content" || len(body.Input) != 7 {
		t.Fatal("wrong wire input length or include")
	}
	a := body.Input
	if a[1].EncryptedContent != "CIPHER" || a[2].Phase != "commentary" || a[2].Content[0].Text != "Смотрю." || a[3].CallID != "c" || a[4].EncryptedContent != "CIPHER2" || a[5].Phase != "final_answer" || a[5].Content[0].Text != "Готово." || a[6].Type != "function_call_output" {
		t.Fatal("wire order, phase or visible content changed")
	}
	for _, mode := range []string{"account", "model", "instructions", "summary", "mod", "claude"} {
		t.Run(mode, func(t *testing.T) {
			other, account := req, "account1"
			switch mode {
			case "account":
				account = "account2"
			case "model":
				other.Model = "gpt-6.2-astra"
			case "instructions":
				other.System += " changed"
			case "summary":
				other.Messages = append([]conversation.Message(nil), req.Messages...)
				other.Messages[0].Text = "summary"
			case "mod":
				other.Provider = "mod/test"
			case "claude":
				other.Provider = "claude"
			}
			var b []byte
			switch mode {
			case "claude":
				_, _, b, err = claudeRequest(other)
			case "mod":
				var o object
				o, _, err = protocolBody("openai-responses", other)
				if err == nil {
					b, err = json.Marshal(o)
				}
			default:
				b = payload(other, account)
			}
			if err != nil || bytes.Contains(b, []byte("CIPHER")) || !bytes.Contains(b, []byte("Готово.")) || !bytes.Contains(b, []byte("read_file")) {
				t.Fatal("incompatible destination or stale prefix leaked replay or lost transcript", err)
			}
		})
	}
}

func TestCodexReplayStreamLimitsAndConflicts(t *testing.T) {
	const start = `data: {"type":"response.output_item.done","output_index":0,"item":{"id":"r","type":"reasoning","encrypted_content":"cipher"}}` + "\n"
	const done = `data: {"type":"response.completed","response":{"status":"completed"}}`
	r, err := readCodex(strings.NewReader(start+start+done), nil)
	if err != nil || r.ProviderReplay == nil || len(r.ProviderReplay.Parts) != 1 {
		t.Fatal("duplicate records should merge with an omitted terminal output", err)
	}
	for _, event := range []string{
		`data: {"type":"response.output_item.done","output_index":1,"item":{"id":"r","type":"reasoning","encrypted_content":"cipher"}}`,
		`data: {"type":"response.completed","response":{"output":[{"type":"reasoning","id":"other","encrypted_content":"cipher"}]}}`,
		`data: {"type":"response.completed","response":{"output":[{"type":"reasoning","id":"r","encrypted_content":"changed"}]}}`,
		`data: {"type":"response.completed","response":{"output":[{"type":"function_call","call_id":"c","name":"read","arguments":"{}"}]}}`,
		`data: {"type":"response.output_item.done","output_index":1,"item":{"type":"reasoning","encrypted_content":"` + strings.Repeat("x", maxCodexReplayBytes) + `"}}`,
	} {
		r, err := readCodex(strings.NewReader(start+event+"\n"+done), nil)
		if err == nil || r.ProviderReplay != nil || len(r.Calls) > 0 {
			t.Fatal("accepted conflicting or oversize state")
		}
	}
}

func TestCodexIncompleteDoesNotExposePartialTool(t *testing.T) {
	const partial = `data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","call_id":"c","name":"read","arguments":"{}"}}` + "\n"
	for _, event := range []string{
		`data: {"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","content":[{"type":"output_text","text":"partial"}]},{"type":"function_call","arguments":"unfinished"}]}}`,
		`data: {"type":"response.completed","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","content":[{"type":"output_text","text":"partial"}]}]}}`,
	} {
		r, err := readCodex(strings.NewReader(partial+event), nil)
		var incomplete *conversation.IncompleteError
		if !errors.As(err, &incomplete) || incomplete.Reason != "max_output_tokens" || len(r.Calls) > 0 || r.Text != "partial" || r.ProviderReplay != nil {
			t.Fatal("expected a recoverable incomplete response with no executable tools", err)
		}
	}
	for _, event := range []string{
		`data: {"type":"response.failed","response":{"error":{"code":"context_length_exceeded","message":"private"}}}`,
		`data: {"type":"error","code":"context_length_exceeded","message":"private"}`,
	} {
		_, err := readCodex(strings.NewReader(event), nil)
		var limit *conversation.ContextLimitError
		if !errors.As(err, &limit) || strings.Contains(err.Error(), "private") {
			t.Fatal("expected a redacted context-limit error")
		}
	}
}
