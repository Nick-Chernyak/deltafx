package main

import (
	"context"
	"testing"

	"deltafx/internal/catalog"
	"deltafx/internal/engine"
	"deltafx/internal/ui"
)

func TestSidebarRestoresClosedBranchFamilyFromJournals(t *testing.T) {
	dir, workspace := t.TempDir(), t.TempDir()
	t.Setenv("DFX_HOME", dir)
	parent, err := engine.Open(context.Background(), "codex", workspace, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	child, err := parent.CreateSubsession("First")
	if err != nil {
		t.Fatal(err)
	}
	sibling, err := parent.CreateSubsession("Second")
	if err != nil {
		t.Fatal(err)
	}
	fork, err := parent.Fork()
	if err != nil {
		t.Fatal(err)
	}
	parent.Close()
	childChat, err := engine.Open(context.Background(), "codex", workspace, child.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	grandchild, err := childChat.CreateSubsession("Nested")
	childChat.Close()
	if err != nil {
		t.Fatal(err)
	}

	state := catalog.State{ActiveWorkspace: "w", Workspaces: []catalog.Workspace{{
		ID: "w", Path: workspace, ActiveChat: "tab", Chats: []catalog.Chat{
			{ID: "blank", Title: "Independent blank chat", Provider: "codex"},
			{ID: "tab", Title: "Nested", Session: grandchild.ID, Provider: "codex"},
		},
	}}}
	a := &app{}
	ws := a.screenState(state).Workspaces[0]
	if len(ws.Chats) != 2 || ws.Chats[1].ID != "tab" || ws.Chats[1].SessionID != grandchild.ID || ws.Chats[1].BranchParentID != child.ID {
		t.Fatalf("unexpected open tabs: %+v", ws.Chats)
	}
	if ws.Chats[1].BranchPath != "New chat › First › Nested" {
		t.Fatalf("wrong breadcrumb %q", ws.Chats[1].BranchPath)
	}
	closed := map[string]ui.Chat{}
	for _, row := range ws.SavedBranchChats {
		if row.ID != "" {
			t.Fatal("closed node was given a tab ID")
		}
		closed[row.SessionID] = row
	}
	if len(closed) != 3 || closed[parent.ID].SessionID != parent.ID || closed[child.ID].BranchParentID != parent.ID || closed[sibling.ID].BranchParentID != parent.ID {
		t.Fatalf("wrong family for reopened grandchild: %+v", closed)
	}
	if _, ok := closed[fork.ID]; ok {
		t.Fatal("independent fork joined the tree")
	}
	state.Workspaces[0].Chats = state.Workspaces[0].Chats[:1]
	if got := a.screenState(state).Workspaces[0].SavedBranchChats; len(got) != 0 {
		t.Fatal("closed family remained in an unrelated tab", got)
	}
}

func TestRenamedBranchUsesCurrentTitleAndKeepsReportAttribution(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DFX_HOME", dir)
	store, err := catalog.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Workspace(t.TempDir(), "codex")
	if err != nil {
		t.Fatal(err)
	}
	w := st.Workspaces[0]
	a := newApp(store, "")
	defer a.close()
	act := a.actions()
	created, err := act.NewBranch(w.ActiveChat, "")
	if err != nil {
		t.Fatal(err)
	}
	child := created.Workspaces[0].ActiveChat
	_, original, err := a.info(child)
	if err != nil {
		t.Fatal(err)
	}
	first := engine.NewBranchReportID()
	if err = act.PublishBranch(child, first, engine.BranchWaiting, "Before"); err != nil {
		t.Fatal(err)
	}
	created, err = act.NewBranch(child, "Pool")
	if err != nil {
		t.Fatal(err)
	}
	grandchild := created.Workspaces[0].ActiveChat
	const title = "Таймауты API"
	updated, err := act.Rename(w.ID, child, title)
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]string{}
	for _, row := range updated.Workspaces[0].Chats {
		paths[row.ID] = row.BranchPath
	}
	if paths[child] != "New chat › "+title || paths[grandchild] != "New chat › "+title+" › Pool" {
		t.Fatal("rename left stale breadcrumbs", paths)
	}
	nested, err := act.Branches(grandchild)
	if err != nil || nested.ParentID != original.Session || nested.ParentTitle != title || nested.Path != paths[grandchild] {
		t.Fatalf("nested report destination after rename: %+v, %v", nested, err)
	}
	// A retry after renaming is still the original, already-confirmed report.
	if err = act.PublishBranch(child, first, engine.BranchWaiting, "Before"); err != nil {
		t.Fatal(err)
	}
	if err = act.PublishBranch(child, engine.NewBranchReportID(), engine.BranchCompleted, "After"); err != nil {
		t.Fatal(err)
	}
	view, err := act.Branches(w.ActiveChat)
	if err != nil || len(view.Children) != 1 || len(view.Reports) != 2 {
		t.Fatalf("unexpected root listing: %+v, %v", view, err)
	}
	row := view.Children[0]
	if row.Name != title || row.ID != original.Session || row.Report != "After" || row.Status != engine.BranchCompleted {
		t.Fatalf("child row: %+v", row)
	}
	if view.Reports[0].Name != "Branch 1" || view.Reports[1].Name != title || view.Reports[0].ID != row.ID || view.Reports[1].ID != row.ID {
		t.Fatal("incorrect source attribution", view.Reports)
	}
}
