package providers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"deltafx/internal/conversation"
)

func TestCodexHistoryIncludesCallsResultsAndImages(t *testing.T) {
	msgs := []conversation.Message{
		{Role: "user", Text: "screens", Images: []conversation.Image{{Data: "YQ==", MIME: "image/png"}, {Data: "Yg==", MIME: "image/jpeg"}}},
		{Role: "assistant", Text: "Checking.", Calls: []conversation.Call{{ID: "c1", Name: "inspect", Arguments: json.RawMessage(`{"n":1}`)}}},
		{Role: "tool", CallID: "c1", Name: "inspect", Text: "observed"},
	}
	req := conversation.Request{Provider: "codex", System: "Test.", Messages: msgs, Effort: "high"}
	data, err := codexPayload(req, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Model string
		Input []struct {
			Type, Role, Arguments, Output string
			CallID                        string `json:"call_id"`
			Content                       []struct {
				Type string
				URL  string `json:"image_url"`
			}
		}
	}
	if err = json.Unmarshal(data, &body); err != nil {
		t.Fatal(err)
	}
	if body.Model != "test-model" || len(body.Input) != 4 || len(body.Input[0].Content) != 3 || body.Input[0].Content[2].URL != "data:image/jpeg;base64,Yg==" || body.Input[2].Arguments != `{"n":1}` || body.Input[3].CallID != "c1" {
		t.Fatalf("history corrupted: %s", data)
	}
	_, _, input, err := claudeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var cp struct {
		Message struct {
			Content []struct {
				Type, Text string
				Source     struct{ Data string }
			}
		}
	}
	if err = json.Unmarshal(input, &cp); err != nil {
		t.Fatal(err)
	}
	if len(cp.Message.Content) != 3 || !strings.Contains(cp.Message.Content[0].Text, `"call_id":"c1"`) || cp.Message.Content[2].Source.Data != "Yg==" {
		t.Fatalf("missing Claude history or image")
	}
}

func TestCodexStreamAndClaudeToolValidation(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"type":"response.output_text.delta","delta":"Hi"}`,
		`data: {"type":"response.output_item.done","item":{"type":"function_call","name":"read_file","call_id":"c1","arguments":"{\"path\":\"a\"}"}}`,
		`data: {"type":"response.completed","response":{"status":"completed","output":[]}}`,
	}, "\n")
	var out string
	r, err := readCodex(strings.NewReader(stream), func(s string) { out += s })
	if err != nil || out != "Hi" || r.Text != "Hi" || len(r.Calls) != 1 || r.Calls[0].ID != "c1" {
		t.Fatalf("codex: %+v %v", r, err)
	}
	if _, err = readCodex(strings.NewReader("data: [DONE]\n"), nil); err == nil {
		t.Fatal("truncated stream succeeded")
	}
	bad := `{"type":"result","subtype":"success","structured_output":{"content":"","calls":[{"name":"unadvertised","arguments":"{}"}]}}`
	if _, err = readClaude(strings.NewReader(bad), []conversation.Tool{{Name: "read_file"}}); err == nil {
		t.Fatal("unexpected action accepted")
	}
}

func solid(t *testing.T, c color.RGBA) conversation.Image {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return conversation.Image{MIME: "image/png", Data: base64.StdEncoding.EncodeToString(b.Bytes())}
}

// Manual opt-in. Sends synthetic images and tool results to the signed-in account.
func TestLiveSubscription(t *testing.T) {
	p := os.Getenv("DFX_LIVE_PROVIDER")
	if p == "" {
		t.Skip("set DFX_LIVE_PROVIDER=claude or codex")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	req := conversation.Request{Provider: p, System: "Follow the user's instructions exactly. Use the advertised tool to retrieve the marker. Never guess its value.",
		Tools:    []conversation.Tool{{Name: "lookup_marker", Description: "Return a test marker for a pair of colors.", InputSchema: json.RawMessage(`{"type":"object","properties":{"colors":{"type":"string","description":"Two basic English color names in image order"}},"required":["colors"],"additionalProperties":false}`)}},
		Messages: []conversation.Message{{Role: "user", Text: "Identify the colors in the two pictures in order and call lookup_marker with them. Once you get the result, reply with only that marker.", Images: []conversation.Image{solid(t, color.RGBA{0, 0, 255, 255}), solid(t, color.RGBA{255, 0, 0, 255})}}}}
	reply, err := Complete(ctx, req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Calls) != 1 || reply.Calls[0].Name != "lookup_marker" {
		t.Fatalf("expected one proposed tool, got %d", len(reply.Calls))
	}
	call := reply.Calls[0]
	if call.ID == "" {
		call.ID = "call_live_1"
	}
	var args struct{ Colors string }
	if err = json.Unmarshal(call.Arguments, &args); err != nil {
		t.Fatal(err)
	}
	s := strings.ToLower(args.Colors)
	blue, red := strings.Index(s, "blue"), strings.Index(s, "red")
	if blue < 0 || red <= blue {
		t.Fatalf("unexpected color order: %q", s)
	}
	const marker = "DFX-WATER-739"
	req.Messages = append(req.Messages, conversation.Message{Role: "assistant", Text: reply.Text, Calls: []conversation.Call{call}}, conversation.Message{Role: "tool", Name: call.Name, CallID: call.ID, Text: marker})
	reply, err = Complete(ctx, req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Calls) > 0 || !strings.Contains(reply.Text, marker) {
		t.Fatal("tool result was not reflected in the answer")
	}
	t.Log(p, "recognized two images, proposed lookup_marker, and answered from the returned result")
}
