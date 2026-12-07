package catalog

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestRestoreTabsAndFXReferences(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	a, err := store.Workspace(project, "claude")
	if err != nil {
		t.Fatal(err)
	}
	w, c := a.ActiveWorkspace, a.Workspaces[0].ActiveChat
	if err = store.Bind(c, "fx-42"); err != nil {
		t.Fatal(err)
	}
	if err = store.Bind(c, "another"); err == nil {
		t.Fatal("overwrote a saved session")
	}
	if _, err = store.NewChat(w, "codex"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Workspace(t.TempDir(), "claude"); err != nil {
		t.Fatal(err)
	}
	if err = store.Select(w, c); err != nil {
		t.Fatal(err)
	}
	a, err = store.Workspace(project, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Workspaces) != 2 || len(a.Workspaces[0].Chats) != 2 {
		t.Fatal(a)
	}
	other, _ := Open(dir)
	b, err := other.Read()
	if err != nil {
		t.Fatal(err)
	}
	if b.ActiveWorkspace != w || b.Workspaces[0].ActiveChat != c || b.Workspaces[0].Chats[0].Session != "fx-42" {
		t.Fatal(b)
	}
}

func TestConcurrentCatalogEdits(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	st, err := s.Workspace(t.TempDir(), "codex")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			other, _ := Open(dir)
			if _, err := other.NewChat(st.ActiveWorkspace, "claude"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	st, err = s.Read()
	if err != nil || len(st.Workspaces[0].Chats) != 9 {
		t.Fatal(st, err)
	}
}

func TestExistingBrokenCatalogIsPreserved(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tabs.json")
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	s, _ := Open(dir)
	if _, err := s.Workspace(t.TempDir(), "claude"); err == nil {
		t.Fatal("overwrote broken catalog")
	}
	b, _ := os.ReadFile(path)
	if string(b) != "broken" {
		t.Fatal(string(b))
	}
}

func TestCloseTabsAndRecoverUncommittedSession(t *testing.T) {
	s, _ := Open(t.TempDir())
	st, err := s.Workspace(t.TempDir(), "claude")
	if err != nil {
		t.Fatal(err)
	}
	w, c := st.ActiveWorkspace, st.Workspaces[0].ActiveChat
	if err = s.Bind(c, "empty"); err != nil {
		t.Fatal(err)
	}
	if err = s.ForgetPending(c, "different"); err == nil {
		t.Fatal("removed unrelated session reference")
	}
	if err = s.ForgetPending(c, "empty"); err != nil {
		t.Fatal(err)
	}
	if err = s.Bind(c, "saved"); err != nil {
		t.Fatal(err)
	}
	if err = s.Name(c, "Saved chat"); err != nil {
		t.Fatal(err)
	}
	if err = s.ForgetPending(c, "saved"); err == nil {
		t.Fatal("removed confirmed session reference")
	}
	st, err = s.NewChat(w, "codex")
	if err != nil {
		t.Fatal(err)
	}
	second := st.Workspaces[0].ActiveChat
	st, err = s.Close(w, second)
	if err != nil || st.Workspaces[0].ActiveChat != c {
		t.Fatal(st, err)
	}
	st, err = s.Close(w, c)
	if err != nil || len(st.Workspaces[0].Chats) != 0 {
		t.Fatal(st, err)
	}
	if err = s.Select(w, ""); err != nil {
		t.Fatal(err)
	}
	st, err = s.Close(w, "")
	if err != nil || len(st.Workspaces) != 0 || st.ActiveWorkspace != "" {
		t.Fatal(st, err)
	}
}
