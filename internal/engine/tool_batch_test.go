package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"deltafx/internal/conversation"
)

func TestParallelWebFetchThroughChat(t *testing.T) {
	dir := testWorkspace(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var arrived atomic.Int32
	bothStarted := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if arrived.Add(1) == 2 {
			close(bothStarted)
		}
		select {
		case <-bothStarted:
		case <-req.Context().Done():
			return
		}
		fmt.Fprint(w, req.URL.Path)
	}))
	defer server.Close()
	var c *Client
	permissions := 0
	c = openTestChat(t, dir, "", func(ev Event) {
		if ev.Kind == "permission" {
			permissions++
			if err := c.Answer(ev.RequestID, "allow"); err != nil {
				t.Error(err)
			}
		}
	})
	// Use a localhost-only fixture at the network boundary. Production fetch
	// continues to validate and pin public addresses before dialing them.
	c.fetch = func(ctx context.Context, args json.RawMessage) (string, error) {
		var a struct{ URL string }
		if err := json.Unmarshal(args, &a); err != nil {
			return "", err
		}
		req, err := http.NewRequestWithContext(ctx, "GET", a.URL, nil)
		if err != nil {
			return "", err
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		return string(data), err
	}
	steps := 0
	c.complete = func(_ context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
		steps++
		if steps == 1 {
			var calls []conversation.Call
			for _, name := range []string{"first", "second"} {
				args, _ := json.Marshal(map[string]string{"url": server.URL + "/" + name})
				calls = append(calls, conversation.Call{ID: name, Name: "web_fetch", Arguments: args})
			}
			return conversation.Reply{Calls: calls}, nil
		}
		for i, name := range []string{"first", "second"} {
			m := req.Messages[i+2]
			if m.CallID != name || m.Outcome != "finished" || m.Text != "/"+name {
				t.Fatalf("tool %d: %+v", i, m)
			}
		}
		return conversation.Reply{Text: "audit-ok"}, nil
	}
	if err := c.Prompt(ctx, "fetch both pages", nil); err != nil {
		t.Fatal(err)
	}
	if steps != 2 || permissions != 2 || arrived.Load() != 2 {
		t.Fatal(steps, permissions, arrived.Load())
	}
}

func TestModelStepLimitSettingsAndOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DFX_HOME", dir)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"max_agent_steps":17}`), 0600); err != nil {
		t.Fatal(err)
	}
	for env, want := range map[string]uint64{"": 17, "bad": 17, " 5 ": 5, "0": 0} {
		t.Setenv("FX_MAX_AGENT_STEPS", env)
		if got, err := modelStepLimit(); err != nil || got != want {
			t.Fatalf("%q: %d %v", env, got, err)
		}
	}
}

func TestIndependentReadsOverlapAndCommitInOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	arrived := make(chan int, 2)
	release := []chan struct{}{make(chan struct{}), make(chan struct{})}
	done := make(chan struct{})
	var jobs [2]toolJob
	var completed []int
	for i := range jobs {
		jobs[i].run = func(ctx context.Context) (toolOutput, error) {
			arrived <- i
			select {
			case <-release[i]:
				return toolOutput{text: fmt.Sprint(i)}, nil
			case <-ctx.Done():
				return toolOutput{}, ctx.Err()
			}
		}
		jobs[i].after = func() { completed = append(completed, i) }
	}
	go func() { runReadJobs(ctx, jobs[:]); close(done) }()
	for range jobs {
		select {
		case <-arrived:
		case <-ctx.Done():
			t.Fatal("second read waited for first to finish")
		}
	}
	close(release[1])
	close(release[0])
	<-done
	if fmt.Sprint(completed) != "[0 1]" || jobs[0].output.text != "0" || jobs[1].output.text != "1" {
		t.Fatal(completed, jobs)
	}
	if n := readGroupLen([]conversation.Call{{Name: "grep_files"}, {Name: "web_fetch"}, {Name: "write_file"}, {Name: "read_file"}}); n != 2 {
		t.Fatal(n)
	}
}

func TestFXModelStepLimitAndLargeToolBatch(t *testing.T) {
	for _, setting := range []string{"", "1"} {
		t.Run("limit="+setting, func(t *testing.T) {
			t.Setenv("FX_MAX_AGENT_STEPS", setting)
			c := openTestChat(t, testWorkspace(t), "", func(Event) {})
			requests := 0
			c.complete = func(ctx context.Context, req conversation.Request, chunk func(string)) (conversation.Reply, error) {
				requests++
				if requests == 2 {
					results := 0
					for _, m := range req.Messages {
						if m.Role == "tool" {
							if m.CallID != fmt.Sprintf("step1-%d", results) || m.Outcome != "finished" {
								t.Fatalf("tool %d: %+v", results, m)
							}
							results++
						}
					}
					if results != 33 {
						t.Fatalf("received %d tool results", results)
					}
				}
				if requests == 41 {
					return conversation.Reply{Text: "audit-ok"}, nil
				}
				n := 1
				if requests == 1 {
					n = 33
				}
				var calls []conversation.Call
				for i := range n {
					calls = append(calls, conversation.Call{ID: fmt.Sprintf("step%d-%d", requests, i), Name: "glob_files", Arguments: []byte(`{"pattern":"*.txt"}`)})
				}
				return conversation.Reply{Calls: calls}, nil
			}
			err := c.Prompt(t.Context(), "run the audit", nil)
			if setting == "" && (err != nil || requests != 41 || c.j.Messages[len(c.j.Messages)-1].Text != "audit-ok") {
				t.Fatalf("%d: %v", requests, err)
			}
			if setting == "1" && (err == nil || requests != 1 || !strings.Contains(err.Error(), "configured limit of 1")) {
				t.Fatalf("%d: %v", requests, err)
			}
		})
	}
}
