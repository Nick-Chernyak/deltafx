package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"deltafx/internal/catalog"
	"deltafx/internal/engine"
)

func TestFirstSendAfterRenamingActiveBlankChat(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DFX_HOME", dir)
	store, err := catalog.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// This syntactically valid, uninstalled local mod cannot send a model request.
	st, err := store.Workspace(t.TempDir(), "mod/test/local/"+strings.Repeat("0", 64))
	if err != nil {
		t.Fatal(err)
	}
	w := st.Workspaces[0]
	a := newApp(store, "")
	defer a.close()
	if _, err := a.actions().Rename(w.ID, w.ActiveChat, "Черновик"); err != nil {
		t.Fatal(err)
	}
	if err := a.send(w.ActiveChat, "first message", nil); err != nil {
		t.Fatalf("first Enter after rename: %v", err)
	}
}

func TestRenameSidebarItemsAcrossRestart(t *testing.T) {
	dir, project := t.TempDir(), t.TempDir()
	t.Setenv("DFX_HOME", dir)
	store, err := catalog.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Workspace(project, "codex")
	if err != nil {
		t.Fatal(err)
	}
	w, original := s.Workspaces[0], s.Workspaces[0].ActiveChat
	s, err = store.NewChat(w.ID, "claude")
	if err != nil {
		t.Fatal(err)
	}
	active := s.Workspaces[0].ActiveChat
	a := newApp(store, "")
	defer a.close()
	for _, invalid := range []string{"  ", "a\nb", strings.Repeat("ё", 161)} {
		if _, err := a.rename(w.ID, original, invalid); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
	if _, err := a.rename(w.ID, "", "  Мои задачи  "); err != nil {
		t.Fatal(err)
	}
	state, err := a.rename(w.ID, original, "  New chat  ")
	if err != nil {
		t.Fatal(err)
	}
	if ws := state.Workspaces[0]; ws.Title != "Мои задачи" || ws.Path != w.Path || ws.ActiveChat != active {
		t.Fatalf("unexpected workspace after rename: %+v", ws)
	}
	stored, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	_, chat, found := stored.FindChat(original)
	if !found || chat.Session == "" || chat.Pending {
		t.Fatalf("renamed blank chat missing a confirmed journal: %+v", chat)
	}
	c, err := engine.Open(context.Background(), "codex", project, chat.Session, nil)
	if err != nil {
		t.Fatal("inactive chat kept busy after rename:", err)
	}
	if title, explicit := c.ManualTitle(); !explicit || title != "New chat" {
		t.Fatalf("manual default title lost: %q, %v", title, explicit)
	}
	if _, err = a.rename(w.ID, original, "locked"); !errors.Is(err, engine.ErrSessionInUse) {
		t.Fatalf("renaming a locked chat: %v", err)
	}
	c.Close()
	if _, err := a.rename("incorrect workspace", original, "wrong"); err == nil {
		t.Fatal("renamed an item in the wrong workspace")
	}
	state, err = a.rename(w.ID, original, "Ёж 🦔")
	if err != nil || state.Workspaces[0].Chats[0].Title != "Ёж 🦔" || state.Workspaces[0].ActiveChat != active || len(a.chats) != 0 {
		t.Fatalf("saved background chat: %v, %v", state, err)
	}
	rows, err := a.history(w.ID)
	if err != nil || len(rows) != 1 || rows[0].Title != "Ёж 🦔" {
		t.Fatalf("saved history: %v, %v", rows, err)
	}
	if _, err = a.closeTab(w.ID, ""); err != nil {
		t.Fatal(err)
	}
	again, err := catalog.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := again.Workspace(project, "codex")
	if err != nil || reopened.Workspaces[0].Title != "Мои задачи" || reopened.Workspaces[0].Path != w.Path {
		t.Fatal("workspace alias lost after closing and reopening the folder", err)
	}
	b := newApp(again, "")
	defer b.close()
	state, err = b.resume(reopened.ActiveWorkspace, chat.Session)
	if err != nil || state.Workspaces[0].Chats[1].Title != "Ёж 🦔" {
		t.Fatal("renamed history did not resume under its new name", err)
	}
	// Simulate failure after a journal commit and before the tab cache write.
	tab := state.Workspaces[0].ActiveChat
	if err := again.Rename(tab, "stale cached title"); err != nil {
		t.Fatal(err)
	}
	if err = b.activate(tab); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(5 * time.Second)
	for {
		select {
		case e := <-b.events:
			if e.Kind == "ready" {
				_, got, err := b.info(tab)
				if err != nil || got.Title != "Ёж 🦔" {
					t.Fatal("open failed to repair cached title", err)
				}
				return
			}
		case <-timeout:
			t.Fatal("timed out reopening renamed chat")
		}
	}
}
