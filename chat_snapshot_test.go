package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"deltafx/internal/catalog"
	"deltafx/internal/engine"
)

func TestChatLockHolderProcess(t *testing.T) {
	dir := os.Getenv("DFX_LOCK_FIXTURE_DIR")
	if dir == "" {
		t.Skip("test subprocess")
	}
	c, err := engine.Open(context.Background(), "codex", dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.Rename("Window one"); err != nil {
		t.Fatal(err)
	}
	fmt.Println(c.ID)
	bufio.NewReader(os.Stdin).ReadString('\n')
}

func TestTwoWindowsCanViewForkAndReopenALockedChat(t *testing.T) {
	dir, project := t.TempDir(), t.TempDir()
	t.Setenv("DFX_HOME", dir)
	t.Setenv("DFX_LOCK_FIXTURE_DIR", project)
	proc := exec.Command(os.Args[0], "-test.run=^TestChatLockHolderProcess$")
	input, err := proc.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := proc.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = proc.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		input.Close()
		if proc.ProcessState == nil {
			proc.Wait()
		}
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(line)
	s, err := catalog.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.Workspace(project, "codex")
	if err != nil {
		t.Fatal(err)
	}
	w := st.Workspaces[0]
	tab := w.ActiveChat
	if err = s.Bind(tab, id); err != nil {
		t.Fatal(err)
	}
	a := newApp(s, "")
	defer a.close()
	wait := func(kind string) {
		t.Helper()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case e := <-a.events:
				if e.Kind == "error" || e.Kind == "open-error" {
					t.Fatal(e.Text)
				}
				if e.Kind == "ready" && kind == "viewing" {
					t.Fatal("locked view reported ready")
				}
				if e.Kind == kind {
					return
				}
			case <-timer.C:
				t.Fatal("waiting for", kind)
			}
		}
	}
	if err = a.activate(tab); err != nil {
		t.Fatal(err)
	}
	wait("viewing")
	if _, err = a.direct(tab, "fork", ""); err != nil {
		t.Fatal(err)
	}
	wait("tabs")
	history, err := engine.History(project)
	if err != nil || len(history) != 2 {
		t.Fatal(history, err)
	}
	if err = input.Close(); err != nil {
		t.Fatal(err)
	}
	if err = proc.Wait(); err != nil {
		t.Fatal(err)
	}
	if err = a.activate(tab); err != nil {
		t.Fatal(err)
	}
	wait("ready")
	if _, err = a.direct(tab, "rename", "Window two"); err != nil {
		t.Fatal(err)
	}
}

func TestFreshTabInTwoWindowsOwnsOneJournal(t *testing.T) {
	dir, project := t.TempDir(), t.TempDir()
	t.Setenv("DFX_HOME", dir)
	store, err := catalog.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Workspace(project, "codex")
	if err != nil {
		t.Fatal(err)
	}
	w := st.Workspaces[0]
	old := w.Chats[0]
	first := newApp(store, "")
	defer first.close()
	client, err := first.open(w, &old)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	otherStore, err := catalog.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	second := newApp(otherStore, "")
	defer second.close()
	stale := w.Chats[0]
	if _, err := second.open(w, &stale); !errors.Is(err, engine.ErrSessionInUse) {
		t.Fatal(err)
	}
	history, err := engine.History(project)
	if err != nil || len(history) != 1 || history[0].ID != stale.Session {
		t.Fatal(history, err)
	}
}
