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
	turn := 0
	c.complete = func(ctx context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
		isParent := r.Messages[0].Text == "private-parent-text"
		if !isParent {
			if r.Model != "test-model" || r.Effort != "high" || r.Provider != "codex" {
				return conversation.Reply{}, errors.New("worker settings not inherited")
			}
			write := false
			for _, tool := range r.Tools {
				if tool.Name == "edit_file" {
					write = true
				}
			}
			if !write {
				return conversation.Reply{}, errors.New("worker missing workspace edit tool")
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
			return conversation.Reply{Text: "Checking in the background"}, nil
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
	if _, ok := seen.Load("Checking in the background"); !ok {
		t.Fatal("parent final response was withheld until its worker finished")
	}
	close(release)
	if err := c.waitChildren(ctx, "verify"); err != nil {
		t.Fatal(err)
	}
	if err := c.RunInput(ctx, ReportPrompt(), nil); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Confirmed blue-heron", "verify · read_file · fact.txt"} {
		if _, ok := seen.Load(text); !ok {
			t.Fatalf("missing UI event %q", text)
		}
	}
	id := c.ID
	childID := c.j.Children["verify"]
	c.Close()
	child := openTestChat(t, ws, childID, nil)
	if child.j.ParentID != id || child.j.Mode != "ask" {
		t.Fatal("lost worker provenance")
	}
	if _, err := child.Configure(ctx, "mode", "yolo"); err == nil {
		t.Fatal("changed worker permissions")
	}
	if _, err := child.runSubagent(ctx, workerCall("message", "nested", "task"), nil); err == nil {
		t.Fatal("recursive spawn")
	}
	child.Close()
	c = openTestChat(t, ws, id, nil)
	sum, err := c.WorkerSummary("verify")
	if err != nil || !strings.Contains(sum, "blue-heron") {
		t.Fatal(sum, err)
	}
	if _, err = c.runSubagent(ctx, workerCall("close", "verify", ""), nil); err != nil {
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
	if msg, err := c.messageAgent(ctx, "id-2", "inspect", "Other"); err != nil || !strings.Contains(msg, "Sent") {
		t.Fatal("failed to queue overlapping worker message", msg, err)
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
	if _, err = c.runSubagent(ctx, workerCall("message", "../other", "Hi"), nil); err == nil {
		t.Fatal("accepted invalid worker name")
	}
	c.Close()
}

func TestWaitAnyAndSteerDifferentWorkerInSameBatch(t *testing.T) {
	c := openTestChat(t, testWorkspace(t), "", nil)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	started := make(chan string, 2)
	steps := 0
	c.complete = func(ctx context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
		switch req.Messages[0].Text {
		case "delegate":
			steps++
			switch steps {
			case 1:
				return conversation.Reply{Calls: []conversation.Call{workerCall("message", "alpha", "slow"), workerCall("message", "beta", "changeable")}}, nil
			case 2:
				for range 2 {
					select {
					case <-started:
					case <-ctx.Done():
						return conversation.Reply{}, ctx.Err()
					}
				}
				return conversation.Reply{Calls: []conversation.Call{workerCall("wait", "", ""), workerCall("message", "beta", "new scope")}}, nil
			default:
				for _, m := range req.Messages {
					if m.Role == "tool" && strings.Contains(m.Text, "interim on new scope") {
						return conversation.Reply{Text: "received while both still working"}, nil
					}
				}
				return conversation.Reply{}, errors.New("wait resumed without the interim report")
			}
		case "slow", "changeable":
			if len(req.Messages) == 1 {
				started <- req.Messages[0].Text
			} else if m := req.Messages[len(req.Messages)-1]; m.Role == "user" && strings.Contains(m.Text, "new scope") && m.Steering {
				return conversation.Reply{Calls: []conversation.Call{workerCall("message", "parent", "interim on new scope")}}, nil
			}
			<-ctx.Done()
			return conversation.Reply{}, ctx.Err()
		}
		return conversation.Reply{}, errors.New("unexpected new worker turn")
	}
	if err := c.Prompt(ctx, "delegate", nil); err != nil {
		t.Fatal(err)
	}
	if steps != 3 {
		t.Fatalf("parent took %d steps", steps)
	}
	for _, name := range []string{"alpha", "beta"} {
		r, err := c.agentReports(name)
		if err != nil || len(r) != 1 || r[0].Status != "running" {
			t.Fatalf("wait consumed completion, %s: %v %v", name, r, err)
		}
	}
}

func TestSixWorkersRunWithoutAssignmentDeadline(t *testing.T) {
	c := openTestChat(t, testWorkspace(t), "", nil)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	started := make(chan bool, 6)
	c.complete = func(ctx context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
		_, hasDeadline := ctx.Deadline()
		started <- hasDeadline
		<-ctx.Done()
		return conversation.Reply{}, ctx.Err()
	}
	for _, name := range []string{"one", "two", "three", "four", "five", "six"} {
		if _, err := c.messageAgent(ctx, name, name, "wait"); err != nil {
			t.Fatal(err)
		}
	}
	for range 6 {
		select {
		case <-ctx.Done():
			t.Fatal("six different worker model requests did not overlap")
		case timed := <-started:
			if timed {
				t.Fatal("worker inherited a per-assignment deadline")
			}
		}
	}
}

func TestSubagentOpenNameLimitCountsIdleNamesPerParent(t *testing.T) {
	c := openTestChat(t, testWorkspace(t), "", nil)
	for i := range 255 {
		name := fmt.Sprintf("idle-%d", i)
		c.children.workers[name] = &childWorker{name: name, status: "done"}
	}
	c.complete = func(ctx context.Context, req conversation.Request, chunk func(string)) (conversation.Reply, error) {
		return conversation.Reply{Text: "done"}, nil
	}
	if _, err := c.messageAgent(t.Context(), "last", "last", "work"); err != nil {
		t.Fatal("256th child", err)
	}
	if _, err := c.messageAgent(t.Context(), "extra", "extra", "work"); err == nil || !strings.Contains(err.Error(), "256") {
		t.Fatal("257th child", err)
	}
}

func TestNestedWorkerReportsAfterItsOwnerFinishesReply(t *testing.T) {
	root := openTestChat(t, testWorkspace(t), "", nil)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	leafRelease := make(chan struct{})
	root.complete = func(ctx context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
		contains := func(role, text string) bool {
			for _, m := range req.Messages {
				if m.Role == role && strings.Contains(m.Text, text) {
					return true
				}
			}
			return false
		}
		switch req.Messages[0].Text {
		case "root":
			if contains("tool", "leaf checked") {
				return conversation.Reply{Text: "received leaf result"}, nil
			}
			if contains("tool", "coordinator waiting") {
				return conversation.Reply{Text: "received interim"}, nil
			}
			if contains("tool", "started") {
				return conversation.Reply{Text: "parent finished dispatch"}, nil
			}
			return conversation.Reply{Calls: []conversation.Call{workerCall("message", "coordinator", "coordinate")}}, nil
		case "coordinate":
			if contains("tool", "leaf checked") {
				return conversation.Reply{Text: "leaf checked through coordinator"}, nil
			}
			if contains("tool", "started") {
				return conversation.Reply{Text: "coordinator waiting"}, nil
			}
			return conversation.Reply{Calls: []conversation.Call{workerCall("message", "leaf", "inspect")}}, nil
		case "inspect":
			for _, tool := range req.Tools {
				if tool.Name == "subagent" {
					return conversation.Reply{}, errors.New("third-level delegation is enabled")
				}
			}
			select {
			case <-leafRelease:
				return conversation.Reply{Text: "leaf checked"}, nil
			case <-ctx.Done():
				return conversation.Reply{}, ctx.Err()
			}
		}
		return conversation.Reply{}, errors.New("unexpected agent")
	}
	if err := root.Prompt(ctx, "root", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(root.j.Messages[len(root.j.Messages)-1].Text, "received interim") {
		wait, err := root.agentWait("coordinator")
		if err != nil {
			t.Fatal(err)
		}
		if err := wait(ctx); err != nil {
			t.Fatal(err)
		}
		if err := root.RunInput(ctx, ReportPrompt(), nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := root.j.Messages[len(root.j.Messages)-1].Text; got != "received interim" {
		t.Fatal(got)
	}
	close(leafRelease)
	if err := root.waitChildren(ctx, "coordinator"); err != nil {
		t.Fatal(err)
	}
	if err := root.RunInput(ctx, ReportPrompt(), nil); err != nil {
		t.Fatal(err)
	}
	if got := root.j.Messages[len(root.j.Messages)-1].Text; got != "received leaf result" {
		t.Fatal(got)
	}
}

func TestLiveSubagentReadsProject(t *testing.T) {
	p := os.Getenv("DFX_LIVE_SUBAGENT")
	if p == "" {
		t.Skip("set DFX_LIVE_SUBAGENT for a real subscription turn")
	}
	t.Setenv("DFX_CLAUDE_NATIVE", "0") // This fixture checks the Go file reader's output.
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
		t.Fatalf("live read task failed: %s (%v)", result, err)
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
