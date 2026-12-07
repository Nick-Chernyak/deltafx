package engine

import (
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

	"deltafx/internal/conversation"
	"deltafx/internal/mods"
	"deltafx/internal/providers"
)

// A configured model may run on localhost. A failed side request keeps the
// file untouched, but the next identical proposal can be reviewed if the
// endpoint recovers in that same turn. Exercise the real transport and shell.
func TestLocalReviewerOutageAndRecovery(t *testing.T) {
	ws := testWorkspace(t)
	var available atomic.Bool
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string
			Tools []struct {
				Function struct{ Name string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.URL.Path != "/chat/completions" || body.Model != "fixture-reviewer" || len(body.Tools) != 1 || body.Tools[0].Function.Name != "permission_decision" {
			t.Error("review did not use the configured reviewer and its single decision tool")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		sends.Add(1)
		if !available.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"tool_calls":[{"id":"review","function":{"name":"permission_decision","arguments":"{\"decision\":\"clear\",\"rationale\":\"Fixture write requested by the user.\"}"}}]}}],"usage":{"prompt_tokens":200,"completion_tokens":12}}`)
	}))
	defer server.Close()
	t.Cleanup(mods.Close)
	pkg := t.TempDir()
	data := fmt.Sprintf(`{"name":"review-fixture","version":"1.0.0","providers":{"local":{"protocol":"openai-chat-completions","base_url":%q,"auth":{"type":"none"},"reviewer_model":"fixture-reviewer","model_metadata":{"fixture-actor":{},"fixture-reviewer":{}}}}}`, server.URL)
	if err := os.WriteFile(filepath.Join(pkg, "mod.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := mods.Run(ctx, pkg, []string{"add", "--yes", pkg}, nil); err != nil {
		t.Fatal(err)
	}
	routes, err := providers.ModChoices()
	if err != nil || len(routes) != 1 {
		t.Fatal(routes, err)
	}
	client, err := Open(ctx, routes[0].ID, ws, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	const command = "Set-Content -LiteralPath 'recovery.txt' -Value 'test'"
	call := conversation.Call{ID: "first", Name: "shell", Arguments: json.RawMessage(`{"action":"run","command":"` + command + `","profile":"clean"}`)}
	turn := client.startReviewTurn(ctx, "Please create a temporary marker with this PowerShell command: "+command)
	known := map[string]bool{"shell": true}
	before, err := client.performTool(turn, call, known, builtins())
	if err == nil || before.review == nil || before.review.Status != "unavailable" {
		t.Fatalf("outage received outcome %+v, error %v", before, err)
	}
	path := filepath.Join(ws, "recovery.txt")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unreviewed shell action changed the workspace", err)
	}
	failedSends := sends.Load()
	if failedSends == 0 {
		t.Fatal("reviewer was never contacted")
	}
	available.Store(true)
	call.ID = "retry"
	after, err := client.performTool(turn, call, known, builtins())
	if err != nil || after.review == nil || after.review.Status != "clear" || sends.Load() != failedSends+1 {
		t.Fatalf("recovered review received outcome %+v, error %v", after, err)
	}
	if b, err := os.ReadFile(path); err != nil || strings.TrimSpace(string(b)) != "test" {
		t.Fatalf("reviewed shell result: %q, %v", b, err)
	}
	last := client.j.Usage[len(client.j.Usage)-1]
	if last.Purpose != "review" || last.Model != "fixture-reviewer" || last.Input == nil || *last.Input != 200 || last.Output == nil || *last.Output != 12 {
		t.Fatal("missing reviewer usage", last)
	}
}
