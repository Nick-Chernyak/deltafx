package engine

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"deltafx/internal/conversation"
)

func TestMonitorDeliversOutputAndSavesItWithTheTool(t *testing.T) {
	dir := testWorkspace(t)
	notes := make(chan string, 4)
	c := openTestChat(t, dir, "", func(e Event) {
		if e.Kind == "notice" {
			notes <- e.Text
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	call := conversation.Call{ID: "mon", Name: "monitor", Arguments: json.RawMessage(`{"action":"start","label":"build log","command":"Start-Sleep -Seconds 3; Write-Output 'built-42'"}`)}
	initial, err := c.runMonitor(ctx, call)
	if err != nil || !strings.Contains(initial, "Monitoring build log") {
		t.Fatal(initial, err)
	}
	if err = c.add(conversation.Message{Role: "tool", CallID: call.ID, Name: call.Name, Text: initial}); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-notes:
		if !strings.Contains(out, "built-42") {
			t.Fatal(out)
		}
	case <-ctx.Done():
		t.Fatal("monitor missed command output")
	}
	c.Close()
	j, err := readJournal(c.ID)
	if err != nil || len(j.Messages) != 1 || !strings.Contains(j.Messages[0].Text, "built-42") {
		t.Fatal(j.Messages, err)
	}
}

func TestLiveFetchPublicPage(t *testing.T) {
	if os.Getenv("DFX_LIVE_FETCH") != "1" {
		t.Skip("set DFX_LIVE_FETCH=1 to fetch example.com")
	}
	txt, err := fetchURL(context.Background(), json.RawMessage(`{"url":"https://example.com/"}`))
	if err != nil || !strings.Contains(txt, "Example Domain") {
		t.Fatalf("public page: %v, %q", err, txt)
	}
}
