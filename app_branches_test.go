package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"deltafx/internal/catalog"
	"deltafx/internal/engine"
	"deltafx/internal/ui"
)

// Keep the full sequence of model requests, including calls unrelated to the
// expected prompts. That makes an accidental auto-wake visible in this test.
type branchRequests struct {
	sync.Mutex
	messages []string
}

func (r *branchRequests) record(v any) {
	b, _ := json.Marshal(v)
	r.Lock()
	defer r.Unlock()
	r.messages = append(r.messages, string(b))
}

func (r *branchRequests) count() int {
	r.Lock()
	defer r.Unlock()
	return len(r.messages)
}

func (r *branchRequests) containing(marker string) string {
	r.Lock()
	defer r.Unlock()
	for i := len(r.messages) - 1; i >= 0; i-- {
		if strings.Contains(r.messages[i], marker) {
			return r.messages[i]
		}
	}
	return ""
}

const branchSeed = "ROOT_A_DX_01"

func checkBranchActions(t *testing.T, a *app, root string, requests *branchRequests, afterSeed func()) {
	t.Helper()
	const report, later = "SHARED_D_DX_02", "LATER_E_DX_03"
	const probe, again = "CHILD_QUESTION_DX_04", "PARENT_QUESTION_DX_05"
	act := a.actions()
	send := func(id, text string) {
		t.Helper()
		if err := act.Send(id, text, nil); err != nil {
			t.Fatal(err)
		}
		collectUntil(t, a, "done")
		a.wg.Wait()
	}
	selectTab := func(state ui.State, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		id := state.Workspaces[0].ActiveChat
		if err = act.ActivateBranch(id); err != nil {
			t.Fatal(err)
		}
		a.wg.Wait()
		return id
	}
	session := func(id string) string {
		_, c, err := a.info(id)
		if err != nil {
			t.Fatal(err)
		}
		return c.Session
	}
	send(root, branchSeed)
	if afterSeed != nil {
		afterSeed()
	}
	rootSession := session(root)
	baseline := requests.count()
	if baseline == 0 {
		t.Fatal("control prompt did not reach the model endpoint")
	}
	source := selectTab(act.NewBranch(root, "API timeouts"))
	sourceSession := session(source)
	if _, err := act.DeleteChat(root); err == nil || !strings.Contains(err.Error(), "API timeouts") {
		t.Fatalf("deleting a parent did not identify its child: %v", err)
	}
	if _, err := act.NewBranch(root, "api timeouts"); err == nil {
		t.Fatal("duplicate sibling name was accepted")
	}
	d := engine.NewBranchReportID()
	for range 2 {
		if err := act.PublishBranch(source, d, "waiting", report); err != nil {
			t.Fatal(err)
		}
	}
	if id := selectTab(act.OpenBranch(source, rootSession)); id != root {
		t.Fatal("up opened a different root")
	}
	sibling := selectTab(act.NewBranch(root, ""))
	if session(sibling) == sourceSession {
		t.Fatal("siblings share a journal")
	}
	if _, err := act.OpenBranch(sibling, sourceSession); err == nil {
		t.Fatal("opened a sibling as a direct relative")
	}
	selectTab(act.OpenBranch(sibling, rootSession))
	selectTab(act.OpenBranch(root, sourceSession))
	w, _, err := a.info(source)
	if err != nil {
		t.Fatal(err)
	}
	const renamed = "Таймауты API"
	if _, err := act.Rename(w.ID, source, renamed); err != nil {
		t.Fatal(err)
	}
	if err := act.PublishBranch(source, engine.NewBranchReportID(), "completed", later); err != nil {
		t.Fatal(err)
	}
	state, err := act.DeleteChat(source)
	if err != nil || len(state.Workspaces[0].Chats) != 2 {
		t.Fatalf("delete leaf: %v", err)
	}
	view, err := act.Branches(root)
	if err != nil || len(view.Children) != 1 || view.Children[0].Name != "Branch 1" || len(view.Reports) != 2 || !view.Reports[0].Deleted {
		t.Fatalf("root view after deletion: %+v, %v", view, err)
	}
	if view.Reports[0].Name != "API timeouts" || view.Reports[1].Name != renamed ||
		view.Reports[0].ID != sourceSession || view.Reports[1].ID != sourceSession {
		t.Fatalf("report attribution changed after rename or deletion: %+v", view.Reports)
	}
	if got := requests.count() - baseline; got != 0 {
		t.Fatalf("branch creation, navigation and publication made %d model requests", got)
	}
	t.Log("model requests during /dx, /dx new, list, up, open, rename, report and leaf deletion: 0")

	send(sibling, probe)
	input := requests.containing(probe)
	if !strings.Contains(input, branchSeed) || strings.Count(input, report) != 1 || strings.Contains(input, later) {
		t.Fatal("first sibling question received an incorrect conversation or publication boundary")
	}
	send(root, again)
	input = requests.containing(again)
	if strings.Count(input, report) != 1 || strings.Count(input, later) != 1 || strings.Contains(input, probe) {
		t.Fatal("first parent question lost or duplicated a report, or received private sibling text")
	}
}

func TestSubsessionActionsDoNotGenerate(t *testing.T) {
	requests := &branchRequests{}
	a, root, _ := backgroundApp(t, func(_ context.Context, req backgroundRequest) map[string]any {
		requests.record(req.Messages)
		return map[string]any{"role": "assistant", "content": "Completed fixture turn."}
	})
	checkBranchActions(t, a, root, requests, nil)
}

func TestInstalledClaudeSubsessionActionsDoNotGenerate(t *testing.T) {
	if os.Getenv("DFX_TEST_NATIVE_CLAUDE") == "" {
		t.Skip("set DFX_TEST_NATIVE_CLAUDE=1 for the offline Claude CLI test")
	}
	profileDir, cfg, workspace := t.TempDir(), t.TempDir(), t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DFX_HOME", profileDir)
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	t.Setenv("CLAUDE_CODE_DISABLE_AUTO_MEMORY", "1")
	t.Setenv("CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL", "1")
	t.Setenv("DISABLE_AUTOUPDATER", "1")
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		t.Setenv(k, "http://127.0.0.1:1")
	}
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	requests := &branchRequests{}
	const focus, compacted = "DX_FIXTURE_COMPACT_FOCUS", "DX_FIXTURE_CLAUDE_SUMMARY"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Model    string
			Stream   bool
			Messages json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "bad request", 400)
			return
		}
		requests.record(req.Messages)
		msg := map[string]any{"id": fmt.Sprintf("msg_fixture_%d", requests.count()), "type": "message", "role": "assistant", "model": req.Model,
			"usage": map[string]int{"input_tokens": 64, "output_tokens": 5}}
		answer := "Completed fixture turn."
		if strings.Contains(string(req.Messages), focus) {
			answer = "<summary>" + compacted + " " + branchSeed + "</summary>"
		}
		if !req.Stream {
			msg["stop_reason"] = "end_turn"
			msg["content"] = []map[string]string{{"type": "text", "text": answer}}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(msg)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		write := func(event string, data map[string]any) {
			data["type"] = event
			b, _ := json.Marshal(data)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		}
		msg["content"] = []any{}
		write("message_start", map[string]any{"message": msg})
		write("content_block_start", map[string]any{"index": 0, "content_block": map[string]string{"type": "text", "text": ""}})
		write("content_block_delta", map[string]any{"index": 0, "delta": map[string]string{"type": "text_delta", "text": answer}})
		write("content_block_stop", map[string]any{"index": 0})
		write("message_delta", map[string]any{"delta": map[string]string{"stop_reason": "end_turn"}, "usage": map[string]int{"output_tokens": 5}})
		write("message_stop", map[string]any{})
	}))
	defer server.Close()
	settings, _ := json.Marshal(map[string]any{"env": map[string]string{"ANTHROPIC_API_KEY": "offline-fixture", "ANTHROPIC_BASE_URL": server.URL}})
	if err := os.WriteFile(filepath.Join(cfg, "settings.json"), settings, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := catalog.Open(profileDir)
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.Workspace(workspace, "claude")
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(store, "")
	defer a.close()
	root := state.Workspaces[0].ActiveChat
	checkBranchActions(t, a, root, requests, func() {
		if _, err := a.direct(root, "compact", focus); err != nil {
			t.Fatal(err)
		}
		if requests.containing(focus) == "" {
			t.Fatal("control compaction did not reach the local model")
		}
	})
	if !strings.Contains(requests.containing("CHILD_QUESTION_DX_04"), compacted) {
		t.Fatal("the native child did not inherit the actual Claude compaction summary")
	}
}
