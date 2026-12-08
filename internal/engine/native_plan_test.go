package engine

import (
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestNativePlanPreviewStopsAtCurrentUserTurn(t *testing.T) {
	c := &Client{}
	c.j.Messages = []conversation.Message{{Role: "assistant", Text: "old plan"}, {Role: "user", Text: "new task"}}
	if strings.Contains(c.nativePlanPreview(), "old plan") {
		t.Fatal("offered an unrelated plan for approval")
	}
	c.j.Messages = append(c.j.Messages, conversation.Message{Role: "assistant", Text: "1. Inspect the package."}, conversation.Message{Role: "assistant", Calls: []conversation.Call{{Name: "ExitPlanMode"}}})
	if !strings.HasSuffix(c.nativePlanPreview(), "1. Inspect the package.") {
		t.Fatal("plan text was missing from the approval")
	}
}
