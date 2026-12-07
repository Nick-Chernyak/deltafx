package main

import (
	"context"
	"testing"

	"deltafx/internal/catalog"
	"deltafx/internal/engine"
)

func TestDeleteSelectedChatLeavesItsNeighbors(t *testing.T) {
	profile, project := t.TempDir(), t.TempDir()
	t.Setenv("DFX_HOME", profile)
	store, err := catalog.Open(profile)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Workspace(project, "codex")
	if err != nil {
		t.Fatal(err)
	}
	w := st.Workspaces[0]
	first := w.ActiveChat
	st, err = store.NewChat(w.ID, "claude")
	if err != nil {
		t.Fatal(err)
	}
	second := st.Workspaces[0].ActiveChat
	c, err := engine.Open(context.Background(), "codex", project, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Bind(first, c.ID); err != nil {
		c.Close()
		t.Fatal(err)
	}
	a := newApp(store, "")
	defer a.close()
	a.chats[first] = &chatProcess{client: c, working: true}
	if _, err = a.deleteChat(first); err == nil {
		t.Fatal("deleted an active chat")
	}
	a.chats[first].working = false
	screen, err := a.deleteChat(first)
	if err != nil {
		t.Fatal(err)
	}
	if len(screen.Workspaces) != 1 || len(screen.Workspaces[0].Chats) != 1 || screen.Workspaces[0].ActiveChat != second {
		t.Fatal(screen)
	}
	history, err := engine.History(project)
	if err != nil || len(history) != 0 {
		t.Fatal(history, err)
	}
	screen, err = a.deleteChat(second)
	if err != nil || len(screen.Workspaces) != 1 || len(screen.Workspaces[0].Chats) != 0 {
		t.Fatal(screen, err)
	}
}
