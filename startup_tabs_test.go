package main

import (
	"testing"

	"deltafx/internal/catalog"
)

func TestFolderLaunchAndWorkspaceSwitcherShareSavedChats(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DFX_HOME", dir)
	store, err := catalog.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	first, second := t.TempDir(), t.TempDir()
	t.Chdir(first)
	st, err := startupTabs(store, "", false)
	if err != nil || len(st.Workspaces) != 1 {
		t.Fatalf("launch: %+v, %v", st, err)
	}
	w := st.Workspaces[0]
	folder := newApp(store, "")
	defer folder.close()
	folder.folderID = w.ID
	st, err = startupTabs(store, second, false)
	if err != nil || st.ActiveWorkspace == w.ID {
		t.Fatalf("explicit folder: %+v, %v", st, err)
	}
	// A second terminal selected another working directory in the same profile.
	for _, current := range []bool{false, true} {
		if current {
			st, err = startupTabs(store, "", false)
			if err != nil || st.ActiveWorkspace != w.ID {
				t.Fatalf("reopen current directory: %+v, %v", st, err)
			}
		}
		view := folder.screenState(st)
		if view.WorkspaceSwitcher || len(view.Workspaces) != 1 || view.ActiveWorkspace != w.ID ||
			view.Workspaces[0].ActiveChat != w.ActiveChat {
			t.Fatalf("folder window drifted to another directory or lost its saved chat: %+v", view)
		}
	}
	st, err = startupTabs(store, "", true)
	view := (&app{}).screenState(st)
	if err != nil || !view.WorkspaceSwitcher || len(view.Workspaces) != 2 || view.ActiveWorkspace != w.ID {
		t.Fatalf("workspace switcher did not restore the catalog: %+v, %v", view, err)
	}
}
