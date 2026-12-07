package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestPersonaReloadsInOpenChatsAcrossWorkspaces(t *testing.T) {
	first := openTestChat(t, testWorkspace(t), "", nil)
	second := openTestChat(t, t.TempDir(), "", nil)
	path := filepath.Join(os.Getenv("DFX_HOME"), "PERSONA.md")
	const v1 = "Сначала покажи рабочий пример."
	const v2 = "Добавляй короткие пояснения."
	const local = "Only this workspace uses tabs."
	if err := os.WriteFile(filepath.Join(first.j.Workspace, "AGENTS.md"), []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	send := func(c *Client) string {
		t.Helper()
		var system string
		c.complete = func(_ context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
			system = req.System
			return conversation.Reply{Text: "done"}, nil
		}
		if err := c.Prompt(t.Context(), "hello", nil); err != nil {
			t.Fatal(err)
		}
		if system == "" {
			t.Fatal("model received no system instructions")
		}
		return system
	}
	baseline := send(first)
	if err := os.WriteFile(path, []byte("\ufeff"+v1+"\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := send(first); !strings.Contains(got, v1) || strings.Contains(got, "\ufeff") || !strings.Contains(got, local) {
		t.Fatal("first chat lost global or workspace instructions, or forwarded the BOM")
	}
	if err := os.WriteFile(path, []byte(v2), 0600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*Client{first, second} {
		got := send(c)
		if strings.Count(got, v2) != 1 || strings.Contains(got, v1) || strings.Contains(got, local) != (c == first) {
			t.Fatalf("chat %s did not get its workspace rules and exactly the new persona", c.ID)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := send(first); got != baseline {
		t.Fatal("removing the persona did not restore the original system instructions")
	}
}

func TestPersonaReloadsOnSteeredMessage(t *testing.T) {
	c := openTestChat(t, testWorkspace(t), "", nil)
	path := filepath.Join(os.Getenv("DFX_HOME"), "PERSONA.md")
	const updated = "Сперва резюме, затем детали."
	queue := new(SteeringQueue)
	calls := 0
	c.complete = func(ctx context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
		calls++
		if calls == 1 {
			if err := os.WriteFile(path, []byte(updated), 0600); err != nil {
				t.Fatal(err)
			}
			if err := queue.Enqueue("one more thing", nil); err != nil {
				t.Fatal(err)
			}
			return conversation.Reply{}, ctx.Err()
		}
		if !strings.Contains(req.System, updated) || !req.Messages[len(req.Messages)-1].Steering {
			t.Fatal("steered message did not receive the current persona")
		}
		return conversation.Reply{Text: "done"}, nil
	}
	if err := c.PromptWithSteering(t.Context(), "hello", nil, queue); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("got %d model requests, want the initial and steered requests", calls)
	}
}
