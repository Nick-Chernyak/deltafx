package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"deltafx/internal/conversation"
)

func workerCall(action, name, message string) conversation.Call {
	data, _ := json.Marshal(map[string]string{"action": action, "agent": name, "message": message})
	return conversation.Call{ID: makeID(), Name: "subagent", Arguments: data}
}

func TestInterruptedToolboxWorkerHandoffOnResume(t *testing.T) {
	ws := testWorkspace(t)
	parent := openTestChat(t, ws, "", nil)
	call := conversation.Call{ID: "nested", Name: "toolbox", Arguments: []byte(`{"run":"subagent","arguments":{"action":"message","agent":"one","message":"inspect"}}`)}
	if err := parent.add(conversation.Message{Role: "assistant", Calls: []conversation.Call{call}}); err != nil {
		t.Fatal(err)
	}
	child := journal{Summary: Summary{ID: makeID(), Workspace: ws, Provider: "codex", ParentID: parent.ID, Title: "one"}, Version: 1, Mode: "read-only", AgentName: "one", AgentStatus: "done", AgentResult: "checked on disk", AgentCallID: call.ID}
	if err := saveJournal(&child); err != nil {
		t.Fatal(err)
	}
	if err := parent.childRefs("one", child.ID); err != nil {
		t.Fatal(err)
	}
	id := parent.ID
	parent.Close()
	parent = openTestChat(t, ws, id, nil)
	delivered, err := parent.collectReports(context.Background())
	if err != nil || !delivered {
		t.Fatal(delivered, err)
	}
	m := parent.j.Messages[len(parent.j.Messages)-1]
	if m.Name != "toolbox" || m.CallID != call.ID || !strings.Contains(m.Text, "checked on disk") {
		t.Fatal(m)
	}
	parent.Close()
	parent = openTestChat(t, ws, id, nil)
	if delivered, err = parent.collectReports(context.Background()); err != nil || delivered {
		t.Fatal("duplicate delivery", err)
	}
}

func TestSubagentParallelHandoffAndResume(t *testing.T) {
	ws := testWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws, "fact.txt"), []byte("blue-heron"), 0600); err != nil {
		t.Fatal(err)
	}
	var seen sync.Map
	c := openTestChat(t, ws, "", func(e Event) {
		if e.Kind == "tool" || e.Kind == "text" {
			seen.Store(e.Text, true)
		}
	})
	c.j.Model, c.j.Effort = "test-model", "high"
	release := make(chan struct{})
	var once sync.Once
	turn := 0
	c.complete = func(ctx context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
		isParent := false
		for _, tool := range r.Tools {
			if tool.Name == "subagent" {
				isParent = true
			}
		}
		if !isParent {
			if r.Model != "test-model" || r.Effort != "high" || r.Provider != "codex" {
				return conversation.Reply{}, errors.New("worker settings not inherited")
			}
			for _, tool := range r.Tools {
				if needsReview(tool.Name) || tool.Name == "subagent" || tool.Name == "ask_user_question" {
					return conversation.Reply{}, fmt.Errorf("unsafe worker tool %s", tool.Name)
				}
			}
			for _, m := range r.Messages {
				if strings.Contains(m.Text, "private-parent-text") {
					return conversation.Reply{}, errors.New("parent transcript leaked")
				}
			}
			if len(r.Messages) == 1 {
				select {
				case <-ctx.Done():
					return conversation.Reply{}, ctx.Err()
				case <-release:
				}
				return conversation.Reply{Calls: []conversation.Call{{ID: "read", Name: "read_file", Arguments: []byte(`{"path":"fact.txt"}`)}}}, nil
			}
			return conversation.Reply{Text: "Read " + r.Messages[len(r.Messages)-1].Text}, nil
		}
		turn++
		switch turn {
		case 1:
			return conversation.Reply{Calls: []conversation.Call{workerCall("message", "verify", "Read fact.txt")}}, nil
		case 2:
			once.Do(func() { close(release) })
			return conversation.Reply{Text: "Premature"}, nil
		case 3:
			for _, m := range r.Messages {
				if m.Role == "tool" && m.Name == "subagent" && strings.Contains(m.Text, "Read 1: blue-heron") {
					return conversation.Reply{Text: "Confirmed blue-heron"}, nil
				}
			}
		}
		return conversation.Reply{}, errors.New("worker report missing from parent tool output")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := c.Prompt(ctx, "private-parent-text", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := seen.Load("Premature"); ok {
		t.Fatal("displayed a final result before handoff")
	}
	for _, text := range []string{"Confirmed blue-heron", "verify · Read · fact.txt"} {
		if _, ok := seen.Load(text); !ok {
			t.Fatalf("missing UI event %q", text)
		}
	}
	id := c.ID
	childID := c.j.Children["verify"]
	c.Close()
	child := openTestChat(t, ws, childID, nil)
	if child.j.ParentID != id || child.j.Mode != "read-only" {
		t.Fatal("lost worker provenance")
	}
	if _, err := child.Configure(ctx, "mode", "ask"); err == nil {
		t.Fatal("changed worker permissions")
	}
	if _, err := child.runSubagent(ctx, workerCall("message", "nested", "task")); err == nil {
		t.Fatal("recursive spawn")
	}
	child.Close()
	c = openTestChat(t, ws, id, nil)
	sum, err := c.WorkerSummary("verify")
	if err != nil || !strings.Contains(sum, "blue-heron") {
		t.Fatal(sum, err)
	}
	if _, err = c.runSubagent(ctx, workerCall("close", "verify", "")); err != nil {
		t.Fatal(err)
	}
	if _, err = c.WorkerSummary("verify"); err == nil {
		t.Fatal("closed worker name still active")
	}
}

func TestSubagentStopCanBeMonitoredWhileParentBusy(t *testing.T) {
	ws := testWorkspace(t)
	c := openTestChat(t, ws, "", nil)
	c.complete = func(ctx context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
		<-ctx.Done()
		return conversation.Reply{}, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, err := c.messageAgent(ctx, "id-1", "inspect", "Read only"); err != nil {
		t.Fatal(err)
	}
	s, err := c.WorkerSummary("inspect")
	if err != nil || !strings.Contains(s, "running") {
		t.Fatal(s, err)
	}
	if _, err := c.messageAgent(ctx, "id-2", "inspect", "Other"); err == nil {
		t.Fatal("accepted overlapping same worker")
	}
	if _, err = c.StopAgent("inspect"); err != nil {
		t.Fatal(err)
	}
	if err = c.waitChildren(ctx, "inspect"); err != nil {
		t.Fatal(err)
	}
	s, err = c.WorkerSummary("inspect")
	if err != nil || !strings.Contains(s, "stopped") {
		t.Fatal(s, err)
	}
	if _, err = c.runSubagent(ctx, workerCall("message", "../other", "Hi")); err == nil {
		t.Fatal("accepted invalid worker name")
	}
	c.Close()
}

func TestLiveSubagentReadsProject(t *testing.T) {
	p := os.Getenv("DFX_LIVE_SUBAGENT")
	if p == "" {
		t.Skip("set DFX_LIVE_SUBAGENT for a real subscription turn")
	}
	ws := testWorkspace(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	marker := makeID()
	if err := os.WriteFile(filepath.Join(ws, "fact.txt"), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Open(ctx, p, ws, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.messageAgent(ctx, "live", "review", "Use read_file on fact.txt. Report exactly its content."); err != nil {
		t.Fatal(err)
	}
	if err = c.waitChildren(ctx, "review"); err != nil {
		t.Fatal(err)
	}
	result, err := c.WorkerSummary("review")
	if err != nil || !strings.Contains(result, marker) {
		t.Fatalf("live read-only worker failed: %s (%v)", result, err)
	}
	j, err := readJournal(c.j.Children["review"])
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range j.Messages {
		if m.Role == "tool" && m.Name == "read_file" && strings.TrimSpace(m.Text) == "1: "+marker {
			return
		}
	}
	t.Fatal("live worker did not call the Go file reader")
}
