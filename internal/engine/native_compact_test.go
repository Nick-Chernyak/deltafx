package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"
)

func TestNativeAutoCompactDoesNotScheduleAnotherRequest(t *testing.T) {
	dir := testWorkspace(t)
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	t.Setenv("HOME", t.TempDir())
	c, err := Open(t.Context(), "claude", dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.complete = func(context.Context, conversation.Request, func(string)) (conversation.Reply, error) {
		t.Fatal("dfx launched an auxiliary model request")
		return conversation.Reply{}, nil
	}
	c.nativeRun = func(ctx context.Context, o providers.NativeOptions, in <-chan providers.NativeInput, emit func(providers.NativeEvent) error) error {
		if err := emit(providers.NativeEvent{Kind: "init", SessionID: o.SessionID}); err != nil {
			return err
		}
		for i := 0; ; i++ {
			var item providers.NativeInput
			select {
			case next, ok := <-in:
				if !ok {
					return nil
				}
				item = next
			case <-ctx.Done():
				return ctx.Err()
			}
			prompts := []string{"before boundary", "continue"}
			if i >= len(prompts) || item.Kind != "user" || item.Text != prompts[i] {
				return errors.New("unexpected content sent to Claude")
			}
			if err := emit(providers.NativeEvent{Kind: "user", MessageID: item.ID}); err != nil {
				return err
			}
			if i == 0 {
				if err := emit(providers.NativeEvent{Kind: "compact", Text: "auto", MessageID: nativeUUID()}); err != nil {
					return err
				}
			}
			if err := emit(providers.NativeEvent{Kind: "assistant", MessageID: nativeUUID(), Text: "done"}); err != nil {
				return err
			}
			if err := emit(providers.NativeEvent{Kind: "result", Text: "done"}); err != nil {
				return err
			}
		}
	}
	for _, prompt := range []string{"before boundary", "continue"} {
		if err := c.Prompt(t.Context(), prompt, nil); err != nil {
			t.Fatal(err)
		}
	}
	if c.j.Checkpoint != nil || c.j.Native.CompactedThrough != 1 || len(c.j.Messages) != 4 {
		t.Fatal("unexpected archive state after Claude auto-compaction")
	}
	if _, err := c.compactContext(t.Context(), "", "automatic"); err == nil || !strings.Contains(err.Error(), "Claude Code owns compaction") {
		t.Fatalf("dfx compactor accepted native chat: %v", err)
	}
}
