package providers

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

func TestClaudeStreamsOnlyVisibleContentBeforeResult(t *testing.T) {
	in, out := io.Pipe()
	defer in.Close()
	defer out.Close()
	chunks := make(chan string, 20)
	done := make(chan error, 1)
	go func() {
		reply, err := readClaudeStream(in, nil, func(s string) { chunks <- s })
		if err == nil && (reply.Text != "First. Second." || len(reply.Calls) != 0) {
			err = fmt.Errorf("unexpected final result: %+v", reply)
		}
		done <- err
	}()
	send := func(e object) {
		t.Helper()
		if err := json.NewEncoder(out).Encode(object{"type": "stream_event", "event": e}); err != nil {
			t.Fatal(err)
		}
	}
	send(object{"type": "content_block_start", "index": 0, "content_block": object{"type": "tool_use", "name": "StructuredOutput"}})
	partial := func(s string) {
		send(object{"type": "content_block_delta", "index": 0, "delta": object{"type": "input_json_delta", "partial_json": s}})
	}
	partial(`{"calls":[],"content":"First.`)
	select {
	case got := <-chunks:
		if got != "First." {
			t.Fatal(got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no preview before final result")
	}
	partial(` Second."}`)
	fmt.Fprintln(out, `{"type":"result","subtype":"success","structured_output":{"calls":[],"content":"First. Second."}}`)
	out.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	close(chunks)
	var rest strings.Builder
	for s := range chunks {
		rest.WriteString(s)
	}
	if rest.String() != " Second." {
		t.Fatal(rest.String())
	}
}

func TestClaudeStructuredPreviewJSONBoundaries(t *testing.T) {
	input := `{"calls":[{"content":"private arguments","arguments":"\"content\":\"secret\""}],"content":"a\n\uD83C\uDF31\t\/\"z","ignored":"another secret"}`
	for width := 1; width <= len(input); width++ {
		var preview claudePreview
		var got strings.Builder
		for i := 0; i < len(input); i += width {
			got.WriteString(preview.feed(input[i:min(len(input), i+width)]))
		}
		if got.String() != "a\n🌱\t/\"z" {
			t.Fatalf("width %d: %q", width, got.String())
		}
	}
}
