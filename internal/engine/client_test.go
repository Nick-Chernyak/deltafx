package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"deltafx/internal/conversation"
	"deltafx/internal/mcp"
)

func testWorkspace(t *testing.T) string {
	t.Helper()
	t.Setenv("DFX_HOME", t.TempDir())
	return t.TempDir()
}

func TestExplicitDefaultTitleSurvivesFirstTurn(t *testing.T) {
	dir := testWorkspace(t)
	c := openTestChat(t, dir, "", nil)
	if err := c.Rename("New chat"); err != nil {
		t.Fatal(err)
	}
	c.complete = func(context.Context, conversation.Request, func(string)) (conversation.Reply, error) {
		return conversation.Reply{Text: "done"}, nil
	}
	if err := c.Prompt(context.Background(), "Would normally become the title", nil); err != nil {
		t.Fatal(err)
	}
	if name, ok := SavedName(c.ID, dir, "codex"); !ok || name != "New chat" {
		t.Fatalf("autonaming replaced an explicit title: %q, %v", name, ok)
	}
}

func TestFinalTextReconcilesStream(t *testing.T) {
	for _, tt := range []struct {
		final, stream, want, status string
	}{
		{"reading\n\ndone", "reading", "\n\ndone", ""},
		{"reading\n\ndone", "readingdone", "reading\n\ndone", "replace"},
		{"done", "done", "", ""},
	} {
		var got Event
		client := &Client{emit: func(e Event) { got = e }}
		client.finishText("msg", tt.final, tt.stream, false)
		if got.Text != tt.want || got.Status != tt.status || (tt.want != "" && got.MessageID != "msg") {
			t.Fatalf("reconciling %q with %q: %#v", tt.final, tt.stream, got)
		}
	}
}

func openTestChat(t *testing.T, workspace, id string, emit func(Event)) *Client {
	t.Helper()
	c, err := Open(context.Background(), "codex", workspace, id, emit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if id == "" {
		if _, err = c.Configure(context.Background(), "mode", "ask"); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func TestTurnReviewsEachMutationAndStreamsAnswer(t *testing.T) {
	dir := testWorkspace(t)
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("Use Go in this workspace."), 0600); err != nil {
		t.Fatal(err)
	}
	var client *Client
	var allowed, denied, streamed bool
	var states []string
	client = openTestChat(t, dir, "", func(ev Event) {
		switch ev.Kind {
		case "permission":
			if err := client.Answer("invalid-request", "allow"); err == nil {
				t.Error("accepted a stale permission ID")
			}
			if err := client.Answer(ev.RequestID, "always"); err == nil {
				t.Error("accepted an unknown permission option")
			}
			var choice string
			switch ev.ToolID {
			case "w1":
				denied = true
				choice = "deny"
			case "w2":
				allowed = true
				choice = "allow"
			default:
				t.Fatalf("unexpected permission event for %q", ev.ToolID)
			}
			if err := client.Answer(ev.RequestID, choice); err != nil {
				t.Fatal(err)
			}
			if err := client.Answer(ev.RequestID, choice); err == nil {
				t.Error("reused a consumed permission")
			}
		case "tool":
			states = append(states, ev.ToolID+" "+ev.Status)
		case "text":
			if ev.Text == "finished" {
				streamed = true
			}
		}
	})
	step := 0
	client.complete = func(_ context.Context, req conversation.Request, chunk func(string)) (conversation.Reply, error) {
		step++
		switch step {
		case 1:
			if req.Provider != "codex" || !strings.Contains(req.System, "Use Go in this workspace.") {
				t.Fatal("missing provider or workspace instructions")
			}
			if len(req.Messages) != 1 || req.Messages[0].Role != "user" || len(req.Messages[0].Images) != 2 {
				t.Fatalf("initial message: %#v", req.Messages)
			}
			return conversation.Reply{Calls: []conversation.Call{
				{ID: "w1", Name: "write_file", Arguments: []byte(`{"path":"denied.txt","content":"denied"}`)},
				{ID: "w2", Name: "write_file", Arguments: []byte(`{"path":"allowed.txt","content":"allowed"}`)},
				{ID: "r", Name: "read_file", Arguments: []byte(`{"path":"allowed.txt"}`)},
			}}, nil
		case 2:
			if len(req.Messages) != 5 {
				t.Fatalf("missing tool results: %#v", req.Messages)
			}
			if result := req.Messages[2]; result.CallID != "w1" || !strings.Contains(result.Text, "denied") {
				t.Fatalf("denied tool result: %#v", result)
			}
			if result := req.Messages[4]; result.CallID != "r" || result.Text != "1: allowed\n" {
				t.Fatalf("read tool result: %#v", result)
			}
			chunk("finished")
			return conversation.Reply{}, nil
		default:
			t.Fatal("unexpected completion after final reply")
			return conversation.Reply{}, nil
		}
	}
	if err := client.Prompt(context.Background(), "perform changes", []Image{{Data: "YQ==", MIME: "image/png"}, {Data: "Yg==", MIME: "image/png"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "denied.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("denied write: %v", err)
	}
	if !denied || !allowed || !streamed || strings.Join(states, ",") != "w1 running,w1 failed,w2 running,w2 finished,r running,r finished" {
		t.Fatalf("review=%v/%v streamed=%v tool events=%v", denied, allowed, streamed, states)
	}
	j, err := readJournal(client.ID)
	if err != nil || j.Title != "perform changes" || len(j.Messages) != 6 || j.Messages[5].Text != "finished" {
		t.Fatalf("saved journal: %#v %v", j, err)
	}
}

func TestResumeAndForkKeepIndependentHistories(t *testing.T) {
	dir := testWorkspace(t)
	ctx := context.Background()
	start := openTestChat(t, dir, "", nil)
	if _, err := start.Configure(ctx, "mode", "read-only"); err != nil {
		t.Fatal(err)
	}
	start.complete = func(_ context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
		for _, tool := range req.Tools {
			if needsReview(tool.Name) {
				t.Fatalf("advertised %s in read-only mode", tool.Name)
			}
		}
		return conversation.Reply{Text: "first answer"}, nil
	}
	if err := start.Prompt(ctx, "first turn", nil); err != nil {
		t.Fatal(err)
	}
	if other, err := Open(ctx, "codex", dir, start.ID, nil); err == nil {
		other.Close()
		t.Fatal("opened the same journal twice")
	}
	branch, err := start.Fork()
	if err != nil || branch.ID == start.ID {
		t.Fatalf("fork: %#v %v", branch, err)
	}
	start.Close()
	if other, err := Open(ctx, "claude", dir, start.ID, nil); err == nil {
		other.Close()
		t.Fatal("opened journal with different provider")
	}
	if other, err := Open(ctx, "codex", t.TempDir(), start.ID, nil); err == nil {
		other.Close()
		t.Fatal("opened journal in different workspace")
	}
	var replay []string
	child := openTestChat(t, dir, branch.ID, func(e Event) {
		if e.Kind == "user" || e.Kind == "text" {
			replay = append(replay, e.Text)
		}
		if e.Kind == "permission" {
			t.Fatal("read-only mode requested approval")
		}
	})
	if strings.Join(replay, "/") != "first turn/first answer" {
		t.Fatalf("forked replay: %v", replay)
	}
	child.complete = func(_ context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
		switch last := req.Messages[len(req.Messages)-1]; last.Role {
		case "user":
			return conversation.Reply{Calls: []conversation.Call{{ID: "write", Name: "write_file", Arguments: []byte(`{"path":"forbidden.txt","content":"forbidden"}`)}}}, nil
		case "tool":
			if !strings.Contains(last.Text, "read-only") {
				t.Fatalf("missing read-only denial: %#v", last)
			}
		default:
			t.Fatalf("unexpected last message: %#v", last)
		}
		return conversation.Reply{Text: "child only"}, nil
	}
	if err := child.Prompt(ctx, "child turn", nil); err != nil {
		t.Fatal(err)
	}
	child.Close()
	if _, err := os.Stat(filepath.Join(dir, "forbidden.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only write: %v", err)
	}
	replay = nil
	resumed := openTestChat(t, dir, start.ID, func(e Event) {
		if e.Kind == "user" || e.Kind == "text" {
			replay = append(replay, e.Text)
		}
	})
	if strings.Join(replay, "/") != "first turn/first answer" {
		t.Fatalf("parent replay: %v", replay)
	}
	if err := DeleteSession(resumed.ID, dir); err == nil {
		t.Error("deleted open parent")
	}
	if err := DeleteSession(branch.ID, t.TempDir()); err == nil {
		t.Error("deleted fork in different workspace")
	}
	if err := DeleteSession(branch.ID, dir); err != nil {
		t.Fatal(err)
	}
	list, err := History(dir)
	if err != nil || len(list) != 1 || list[0].ID != resumed.ID {
		t.Fatalf("history after deleting fork: %#v %v", list, err)
	}
}

func TestCancelWhileAwaitingApproval(t *testing.T) {
	dir := testWorkspace(t)
	asked := make(chan string, 1)
	c := openTestChat(t, dir, "", func(ev Event) {
		if ev.Kind == "permission" {
			asked <- ev.RequestID
		}
	})
	c.complete = func(context.Context, conversation.Request, func(string)) (conversation.Reply, error) {
		return conversation.Reply{Calls: []conversation.Call{{ID: "pending", Name: "write_file", Arguments: []byte(`{"path":"canceled.txt","content":"no"}`)}}}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Prompt(ctx, "stop before write", nil) }()
	var id string
	select {
	case id = <-asked:
	case <-ctx.Done():
		t.Fatal("permission was never requested")
	}
	if err := c.Prompt(context.Background(), "overlap", nil); err == nil {
		t.Error("accepted a second prompt while waiting for approval")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled prompt returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel failed to release turn")
	}
	if err := c.Answer(id, "allow"); err == nil {
		t.Error("accepted canceled permission")
	}
	if _, err := os.Stat(filepath.Join(dir, "canceled.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file after cancel: %v", err)
	}
}

func TestResumeRecordsInterruptedCallWithoutReplayingIt(t *testing.T) {
	dir := testWorkspace(t)
	c := openTestChat(t, dir, "", nil)
	if err := c.add(conversation.Message{Role: "assistant", Calls: []conversation.Call{{ID: "pending", Name: "write_file", Arguments: []byte(`{"path":"pending.txt","content":"no"}`)}}}); err != nil {
		t.Fatal(err)
	}
	c.Close()
	resumed := openTestChat(t, dir, c.ID, nil)
	if len(resumed.j.Messages) != 2 || resumed.j.Messages[1].CallID != "pending" || !strings.Contains(resumed.j.Messages[1].Text, "Interrupted") {
		t.Fatalf("incomplete tool history: %#v", resumed.j.Messages)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replayed file: %v", err)
	}
}

func TestTurnDiscoversAndReviewsLiveMCP(t *testing.T) {
	dir := testWorkspace(t)
	var requests, otherRequests, calls atomic.Int32
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, &sdk.ServerOptions{PageSize: 7})
	for i := 0; i < 270; i++ {
		sdk.AddTool(server, &sdk.Tool{Name: fmt.Sprintf("action_%03d", i)}, func(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, any, error) {
			return nil, nil, nil
		})
	}
	sdk.AddTool(server, &sdk.Tool{Name: "echo"}, func(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, any, error) {
		calls.Add(1)
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "from reviewed fixture"}}}, nil, nil
	})
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); handler.ServeHTTP(w, r) }))
	defer httpServer.Close()
	small := sdk.NewServer(&sdk.Implementation{Name: "small", Version: "1"}, nil)
	sdk.AddTool(small, &sdk.Tool{Name: "hello"}, func(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, any, error) {
		return nil, nil, nil
	})
	smallHandler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return small }, nil)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherRequests.Add(1)
		smallHandler.ServeHTTP(w, r)
	}))
	defer other.Close()
	defer mcp.Close()
	var output bytes.Buffer
	if exit := mcp.Main([]string{"add", "--global", "--no-login", "fixture", httpServer.URL}, dir, &output, &output); exit != 0 {
		t.Fatal(output.String())
	}
	if exit := mcp.Main([]string{"add", "--global", "--no-login", "unrelated", other.URL}, dir, &output, &output); exit != 0 {
		t.Fatal(output.String())
	}
	var client *Client
	client = openTestChat(t, dir, "", func(ev Event) {
		if ev.Kind != "permission" {
			return
		}
		decision := "deny"
		if ev.ToolID == "second" {
			decision = "allow"
		}
		if err := client.Answer(ev.RequestID, decision); err != nil {
			t.Fatal(err)
		}
	})
	if requests.Load() != 0 {
		t.Fatal("connected to MCP while adding or opening an idle chat")
	}
	const name = "mcp__fixture__echo"
	invoke := func(id, args string) conversation.Reply {
		return conversation.Reply{Calls: []conversation.Call{{ID: id, Name: "toolbox", Arguments: []byte(args)}}}
	}
	client.complete = func(_ context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
		last := req.Messages[len(req.Messages)-1]
		for _, tool := range req.Tools {
			if strings.HasPrefix(tool.Name, "mcp__") {
				t.Fatal("sent MCP tool definitions to the provider", tool.Name)
			}
			if tool.Name == "toolbox" && !strings.Contains(tool.Description, "fixture") {
				t.Fatal("missing server in toolbox menu")
			}
		}
		switch last.CallID {
		case "":
			if requests.Load() != 0 {
				t.Fatal("discovered remote tools before the model opened the catalog")
			}
			return conversation.Reply{Calls: []conversation.Call{{ID: "direct", Name: name, Arguments: []byte("{}")}}}, nil
		case "direct":
			if requests.Load() != 0 || !strings.Contains(last.Text, "toolbox run") {
				t.Fatal("direct call to an unadvertised tool: ", last.Text)
			}
			return invoke("browse", `{"open":"fixture","kind":"mcp_server","limit":1}`), nil
		case "browse":
			var page struct {
				Total int `json:"total_matches"`
				Next  int `json:"next_offset"`
			}
			if err := json.Unmarshal([]byte(last.Text), &page); err != nil || page.Total != 271 || page.Next != 1 {
				t.Fatalf("first page: %s", last.Text)
			}
			return invoke("tail", `{"open":"fixture","offset":270,"limit":1}`), nil
		case "tail":
			if !strings.Contains(last.Text, name) || !strings.Contains(last.Text, `"next_offset":null`) {
				t.Fatalf("last page: %s", last.Text)
			}
			return invoke("lookup", `{"search":"echo","server":"fixture"}`), nil
		case "lookup":
			if !strings.Contains(last.Text, name) || !strings.Contains(last.Text, `"arguments":{`) {
				t.Fatalf("search result: %s", last.Text)
			}
			return conversation.Reply{Calls: []conversation.Call{
				{ID: "first", Name: "toolbox", Arguments: []byte(`{"run":"mcp__fixture__echo","arguments":{}}`)},
				{ID: "second", Name: "toolbox", Arguments: []byte(`{"run":"mcp__fixture__echo","arguments":{}}`)},
			}}, nil
		case "second":
			if len(req.Messages) < 2 || !strings.Contains(req.Messages[len(req.Messages)-2].Text, "denied") || last.Text != "from reviewed fixture" {
				t.Fatalf("tool results: %#v", req.Messages)
			}
			if otherRequests.Load() != 0 {
				t.Fatal("a scoped toolbox operation contacted a different server")
			}
			return invoke("small", `{"open":"unrelated","kind":"mcp_server"}`), nil
		case "small":
			if !strings.Contains(last.Text, "mcp__unrelated__hello") || !strings.Contains(last.Text, `"arguments":{`) {
				t.Fatalf("missing schema in small server listing: %s", last.Text)
			}
		default:
			t.Fatalf("unexpected call ID %q", last.CallID)
		}
		return conversation.Reply{Text: "finished"}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := client.Prompt(ctx, "call the fixture", nil); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("server received %d calls for one accepted permission", calls.Load())
	}
}

func TestLargeToolboxSchemasRemainPageable(t *testing.T) {
	schema, err := json.Marshal(map[string]string{"description": strings.Repeat("x", inlineToolResultBytes)})
	if err != nil {
		t.Fatal(err)
	}
	items := []toolboxItem{{Name: "first", Schema: schema}, {Name: "second", Schema: schema}}
	result, err := renderToolboxPage(items, nil, 0, 20, true)
	if err != nil || len(result) > inlineToolResultBytes || !strings.Contains(result, `"next_offset":1`) || !strings.Contains(result, "first") {
		t.Fatalf("first page lost its continuation: %d bytes, %v", len(result), err)
	}
	result, err = renderToolboxPage(items, nil, 1, 20, true)
	if err != nil || !strings.Contains(result, "second") || !strings.Contains(result, `"next_offset":null`) {
		t.Fatalf("lost last item: %d bytes, %v", len(result), err)
	}
}
