package main

import (
	"context"
	"errors"
	"testing"

	"deltafx/internal/catalog"
)

func TestUsageReadsSelectedTabWithoutStartingSession(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DFX_HOME", dir)
	store, err := catalog.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.Workspace(t.TempDir(), "codex")
	if err != nil {
		t.Fatal(err)
	}
	id := state.Workspaces[0].ActiveChat
	app := newApp(store, "")
	defer app.close()
	for range 2 {
		report, err := app.actions().Usage(context.Background(), id)
		if err != nil || report.Chat.Provider != "codex" || report.Chat.Records != 0 || report.Account.Available {
			t.Fatalf("unexpected usage on blank Codex tab: %+v, %v", report, err)
		}
	}
	state, err = store.Read()
	if err != nil {
		t.Fatal(err)
	}
	_, chat, found := state.FindChat(id)
	if !found || chat.Session != "" || len(app.chats) != 0 {
		t.Fatal("opening usage started or attached a chat")
	}
	state, err = store.NewChat(state.Workspaces[0].ID, "claude")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	report, err := app.actions().Usage(ctx, state.Workspaces[0].ActiveChat)
	if !errors.Is(err, context.Canceled) || report.Chat.Provider != "claude" {
		t.Fatalf("canceled account request lost the selected chat: %+v, %v", report, err)
	}
}
