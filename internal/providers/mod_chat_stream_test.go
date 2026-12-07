package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"deltafx/internal/conversation"
)

func TestConfiguredChat503ThenStreamingToolCall(t *testing.T) {
	firstDelta := make(chan struct{})
	var posts atomic.Int32
	var firstBody []byte
	var firstAt time.Time
	var firstMu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		var req struct {
			Stream        bool
			StreamOptions struct {
				IncludeUsage bool `json:"include_usage"`
			} `json:"stream_options"`
		}
		if json.Unmarshal(data, &req) != nil || !req.Stream || !req.StreamOptions.IncludeUsage || r.Method != "POST" || r.URL.Path != "/chat/completions" || !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			t.Error("wrong request", string(data))
		}
		switch posts.Add(1) {
		case 1:
			firstMu.Lock()
			firstBody, firstAt = data, time.Now()
			firstMu.Unlock()
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(503)
		case 2:
			firstMu.Lock()
			if time.Since(firstAt) < time.Second || !bytes.Equal(data, firstBody) {
				t.Error("retry ignored Retry-After or changed the request")
			}
			firstMu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			fmt.Fprint(w, ": keepalive\r\n\r\n", `data: {"model":"served","choices":[{"index":0,"delta":{"content":"looking "}}]}`, "\r\n\r\n")
			w.(http.Flusher).Flush()
			select {
			case <-firstDelta:
			case <-r.Context().Done():
				return
			}
			fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"up","tool_calls":[{"index":0,"type":"function","id":"c","function":{"name":"read_","arguments":"{\"p\":"}}]}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"file","arguments":"1}"}}]},"finish_reason":"tool_calls"}]}

data: {"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":4}}

data: [DONE]

`)
		default:
			t.Error("unexpected third POST")
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	route := modRoute{BaseURL: srv.URL, Protocol: "openai-chat-completions"}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var deltas []string
	reply, err := route.complete(ctx, conversation.Request{Model: "requested", Messages: []conversation.Message{{Role: "user", Text: "please look"}}}, func(s string) {
		deltas = append(deltas, s)
		if len(deltas) == 1 {
			close(firstDelta)
		}
	}, false)
	if err != nil || posts.Load() != 2 || reply.Text != "looking up" || strings.Join(deltas, "|") != "looking |up" || reply.Model != "served" || len(reply.Calls) != 1 || reply.Calls[0].Name != "read_file" || reply.Calls[0].ID != "c" || string(reply.Calls[0].Arguments) != `{"p":1}` || reply.InputTokens != 12 || reply.Usage.Output == nil || *reply.Usage.Output != 4 {
		t.Fatalf("posts=%d deltas=%v reply=%+v err=%v", posts.Load(), deltas, reply, err)
	}
}

func TestConfiguredChatNeverResendsVisibleOrPermanentFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		partial string
	}{
		{"disconnect after visible text", 200, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n", "partial"},
		{"unauthorized", 401, `{}`, ""},
		{"quota exhausted", 429, `{"error":{"code":"insufficient_quota"}}`, ""},
		{"unsupported", 501, `{}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			route := modRoute{BaseURL: srv.URL, Protocol: "openai-chat-completions"}
			var visible strings.Builder
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			reply, err := route.complete(ctx, conversation.Request{Model: "demo"}, func(v string) { visible.WriteString(v) }, false)
			if err == nil || ctx.Err() != nil || visible.String() != tc.partial || len(reply.Calls) != 0 || posts.Load() != 1 {
				t.Fatal(reply, err, posts.Load())
			}
		})
	}
}

func TestConfiguredChatInterruptedToolArgsAndCancelledWait(t *testing.T) {
	for _, tc := range []struct {
		finish     string
		incomplete bool
	}{{"length", true}, {"content_filter", true}, {"", false}} {
		event := fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c\",\"function\":{\"name\":\"write\",\"arguments\":\"{\"}}]},\"finish_reason\":%q}]}\n\ndata: [DONE]\n\n", tc.finish)
		reply, err := readChatStream(strings.NewReader(event), nil)
		var cut *conversation.IncompleteError
		if err == nil || errors.As(err, &cut) != tc.incomplete || len(reply.Calls) > 0 {
			t.Fatal(reply, err)
		}
	}
	var posts atomic.Int32
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if posts.Add(1) == 1 {
			close(started)
		}
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(503)
	}))
	defer srv.Close()
	route := modRoute{BaseURL: srv.URL, Protocol: "openai-chat-completions"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := route.complete(ctx, conversation.Request{Model: "demo"}, nil, false); done <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("no POST")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || posts.Load() != 1 {
			t.Fatal(err, posts.Load())
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled retry wait blocked")
	}
}
