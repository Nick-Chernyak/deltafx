package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"deltafx/internal/conversation"
)

func savedBranchChat(t *testing.T, ws, owner string) Summary {
	t.Helper()
	j := journal{Version: 1, Summary: Summary{ID: makeID(), Provider: "codex", Workspace: ws, Title: "support duty", ParentID: owner}}
	if err := saveJournal(&j); err != nil {
		t.Fatal(err)
	}
	return j.Summary
}

func saveStoreTestBranch(parent Summary, name string) (Summary, error) {
	return withBranchCreation(parent.Workspace, parent.ID, name, func(name string, reports []BranchReport) (Summary, error) {
		link := &BranchLink{ParentID: parent.ID, Name: name}
		if len(reports) > 0 {
			link.ReportBoundary = reports[len(reports)-1].ID
		}
		j := journal{Version: 1, Summary: Summary{ID: makeID(), Provider: parent.Provider, Workspace: parent.Workspace, Title: name, Branch: link}}
		err := saveJournal(&j)
		return j.Summary, err
	})
}

func TestBranchReportSurvivesClosedSourceAndBusyParent(t *testing.T) {
	ws := testWorkspace(t)
	parent := savedBranchChat(t, ws, "")
	lock, err := lockJournal(parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	child, err := saveStoreTestBranch(parent, "Таймауты")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := saveStoreTestBranch(parent, " таймауты "); err == nil {
		t.Fatal("duplicate sibling name admitted")
	}
	if _, err := saveStoreTestBranch(parent, "\n "); err == nil {
		t.Fatal("empty sibling name admitted")
	}
	id := NewBranchReportID()
	first, err := PublishBranchReport(ws, child.ID, id, BranchWaiting, "Только eu-west")
	if err != nil || first.ParentID != parent.ID || first.SourceName != "Таймауты" {
		t.Fatal(first, err)
	}
	// A crash can leave an unterminated publication. The next writer drops
	// just that tail; completed IDs remain idempotent.
	dir, _ := sessionDir(parent.ID)
	f, err := os.OpenFile(filepath.Join(dir, "branch-inbox", "events.jsonl"), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"id":"partial"`)
	if err = errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	replayed, err := PublishBranchReport(ws, child.ID, id, BranchWaiting, first.Text)
	if err != nil || replayed != first {
		t.Fatal("confirmed publication changed on retry", replayed, err)
	}
	if _, err := PublishBranchReport(ws, child.ID, id, BranchCompleted, first.Text); err == nil {
		t.Fatal("accepted conflicting retry with the same ID")
	}
	second, err := PublishBranchReport(ws, child.ID, NewBranchReportID(), BranchCompleted, "Resolved")
	if err != nil {
		t.Fatal(err)
	}
	children, err := ListBranches(ws, parent.ID)
	if err != nil || len(children) != 1 || children[0].Status != BranchCompleted || children[0].Latest.ID != second.ID {
		t.Fatal(children, err)
	}
	if _, err := PublishBranchReport(ws, parent.ID, NewBranchReportID(), BranchOpen, "wrong"); err == nil {
		t.Fatal("parentless publication accepted")
	}
	other, err := saveStoreTestBranch(parent, "Auth")
	if err != nil || other.Branch.ReportBoundary != second.ID {
		t.Fatal("new sibling missed the latest publication", other, err)
	}
	if _, err := PublishBranchReport(t.TempDir(), child.ID, NewBranchReportID(), BranchOpen, "foreign"); err == nil {
		t.Fatal("wrong workspace accepted")
	}
	if err := DeleteSession(child.ID, ws); err != nil {
		t.Fatal(err)
	}
	reports, err := BranchReports(ws, parent.ID)
	if err != nil || len(reports) != 2 || !reports[0].Deleted || !reports[1].Deleted || reports[0].Text != first.Text || reports[1].ID != second.ID {
		t.Fatal("removed source lost (or duplicated) a report", reports, err)
	}
}

func TestBranchHierarchyReplaysWithoutIndices(t *testing.T) {
	ws := testWorkspace(t)
	root := savedBranchChat(t, ws, "")
	worker := savedBranchChat(t, ws, root.ID)
	branch, err := saveStoreTestBranch(worker, "X")
	if err != nil {
		t.Fatal(err)
	}
	grand, err := saveStoreTestBranch(branch, "X")
	if err != nil {
		t.Fatal("same name under another parent", err)
	}
	for _, s := range []Summary{root, worker, branch, grand} {
		dir, _ := sessionDir(s.ID)
		if err := os.Remove(filepath.Join(dir, "header.json")); err != nil {
			t.Fatal(err)
		}
	}
	if children, err := ListBranches(ws, root.ID); err != nil || len(children) != 0 {
		t.Fatal("worker presented as user branch", children, err)
	}
	if trail, err := BranchTrail(ws, grand.ID); err != nil || len(trail) != 3 || trail[0].ID != worker.ID || trail[2].ID != grand.ID {
		t.Fatal(trail, err)
	}
	if trail, err := BranchTrail(ws, worker.ID); err != nil || len(trail) != 0 {
		t.Fatal("worker parent leaked into branch trail", trail, err)
	}
	if p, err := BranchParent(ws, grand.ID); err != nil || p.ID != branch.ID {
		t.Fatal(p, err)
	}
	for _, id := range []string{root.ID, worker.ID, branch.ID} {
		if err := DeleteSession(id, ws); err == nil || !strings.Contains(err.Error(), "X") {
			t.Fatalf("cascade would orphan a subsession: %s, %v", id, err)
		}
	}
	if _, err := PublishBranchReport(ws, grand.ID, NewBranchReportID(), BranchOpen, "private to X"); err != nil {
		t.Fatal(err)
	}
	if inbox, err := BranchReports(ws, worker.ID); err != nil || len(inbox) != 0 {
		t.Fatal("descendant's report escaped its parent", inbox, err)
	}
}

func TestBranchConcurrentCreationAndPublication(t *testing.T) {
	ws := testWorkspace(t)
	parent, err := Open(t.Context(), "codex", ws, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	var group sync.WaitGroup
	type createResult struct {
		child Summary
		err   error
	}
	created := make(chan createResult, 4)
	for range cap(created) {
		group.Go(func() {
			child, err := parent.CreateSubsession("Same")
			created <- createResult{child, err}
		})
	}
	group.Wait()
	close(created)
	var child Summary
	for r := range created {
		if r.err == nil {
			if child.ID != "" {
				t.Fatal("two sibling names committed")
			}
			child = r.child
		} else if !strings.Contains(r.err.Error(), "already exists") {
			t.Fatal(r.err)
		}
	}
	if child.ID == "" {
		t.Fatal("no successful branch")
	}
	id := NewBranchReportID()
	for range 4 {
		group.Go(func() {
			if _, err := PublishBranchReport(ws, child.ID, id, BranchCompleted, "done"); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if reports, err := BranchReports(ws, parent.ID); err != nil || len(reports) != 1 || reports[0].ID != id {
		t.Fatal(reports, err)
	}
}

func TestSubsessionAutoNamesAreUniqueAmongSiblings(t *testing.T) {
	ws := testWorkspace(t)
	parent, err := Open(t.Context(), "codex", ws, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	child, err := parent.CreateSubsession("bRAnCh 1")
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			if _, err := parent.CreateSubsession(""); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	siblings, err := ListBranches(ws, parent.ID)
	if err != nil || len(siblings) != 3 || siblings[1].Name != "Branch 2" || siblings[2].Name != "Branch 3" {
		t.Fatalf("unexpected sibling names: %+v, %v", siblings, err)
	}
	branch, err := Open(t.Context(), "codex", ws, child.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer branch.Close()
	grandchild, err := branch.CreateSubsession("")
	if err != nil || grandchild.Title != "Branch 1" || grandchild.Branch.ParentID != child.ID {
		t.Fatalf("numbering in new subtree: %+v, %v", grandchild, err)
	}
}

func TestSubsessionRenameKeepsIDsAndPublishedNames(t *testing.T) {
	ws := testWorkspace(t)
	parent, err := Open(t.Context(), "codex", ws, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	child, err := parent.CreateSubsession("")
	if err != nil {
		t.Fatal(err)
	}
	old, err := PublishBranchReport(ws, child.ID, NewBranchReportID(), BranchWaiting, "initial investigation")
	if err != nil || old.SourceName != "Branch 1" {
		t.Fatal(old, err)
	}
	if err := RenameSaved(child.ID, ws, child.Provider, "Cache misses"); err != nil {
		t.Fatal(err)
	}
	list, err := ListBranches(ws, parent.ID)
	if err != nil || len(list) != 1 || list[0].Name != "Cache misses" || list[0].Summary.ID != child.ID || list[0].Latest.SourceName != "Branch 1" {
		t.Fatal("current row or historical publication lost its name", list, err)
	}
	if _, err := parent.CreateSubsession("CACHE MISSES"); err == nil {
		t.Fatal("explicit creation ignored the renamed sibling")
	}
	newChild, err := parent.CreateSubsession("")
	if err != nil || newChild.Title != "Branch 1" {
		t.Fatal("auto naming used the sibling's old title", newChild, err)
	}
	active, err := Open(t.Context(), child.Provider, ws, child.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer active.Close()
	if err := active.Rename("branch 1"); err == nil {
		t.Fatal("live rename accepted a duplicate")
	}
	if err := RenameSaved(newChild.ID, ws, newChild.Provider, "cache MISSES"); err == nil {
		t.Fatal("saved rename accepted a duplicate")
	}
	if err := active.Rename("API cache"); err != nil {
		t.Fatal(err)
	}
	if _, err := PublishBranchReport(ws, child.ID, NewBranchReportID(), BranchCompleted, "resolved"); err != nil {
		t.Fatal(err)
	}
	again, err := PublishBranchReport(ws, child.ID, old.ID, old.Status, old.Text)
	if err != nil || again != old {
		t.Fatal("a retried publication changed after renaming", again, err)
	}
	reports, err := BranchReports(ws, parent.ID)
	if err != nil || len(reports) != 2 || reports[0].SourceName != "Branch 1" || reports[1].SourceName != "API cache" || reports[1].SourceID != child.ID {
		t.Fatal("source names must reflect the time of each publication", reports, err)
	}
	sessions, err := History(ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckBranchDeletion(sessions, parent.ID); err == nil || !strings.Contains(err.Error(), "API cache") {
		t.Fatal("deletion guard did not identify the renamed child", err)
	}
}

func TestBranchSnapshotDoesNotLockWorkspaceWhileClaudeForks(t *testing.T) {
	ws := testWorkspace(t)
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	parent, err := Open(t.Context(), "claude", ws, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	j := &parent.j
	id := nativeUUID()
	j.Messages = []conversation.Message{{Role: "user", Text: "A"}, {Role: "assistant", Text: "done", NativeMessageID: id}}
	j.Native.Started, j.Native.LastMessageID = true, id
	j.CompletedTurn = &branchBoundary{Messages: len(j.Messages), NativeCursor: id}
	if err = saveJournal(j); err != nil {
		t.Fatal(err)
	}
	source, err := saveStoreTestBranch(j.Summary, "incident")
	if err != nil {
		t.Fatal(err)
	}
	early, err := PublishBranchReport(ws, source.ID, NewBranchReportID(), BranchWaiting, "before")
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	type result struct {
		child Summary
		err   error
	}
	created := make(chan result, 1)
	go func() {
		child, err := parent.createSubsession("next incident", func(context.Context, string, string, string) (string, error) {
			close(started)
			<-release
			return nativeUUID(), nil
		})
		created <- result{child, err}
	}()
	select {
	case <-started:
	case r := <-created:
		t.Fatal("provider fork didn't start", r.err)
	case <-time.After(5 * time.Second):
		t.Fatal("provider fork stuck")
	}
	published := make(chan error, 1)
	go func() {
		if err := RenameSaved(source.ID, ws, source.Provider, "next incident"); err == nil {
			published <- errors.New("sibling took the requested name while Claude was forking")
			return
		}
		_, err := PublishBranchReport(ws, source.ID, NewBranchReportID(), BranchCompleted, "during")
		if err == nil && !errors.Is(DeleteSession(parent.ID, ws), ErrSessionInUse) {
			err = errors.New("delete bypassed creator's parent lease")
		}
		published <- err
	}()
	select {
	case err := <-published:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("paused provider fork blocked a report or delete in another window")
	}
	finish()
	r := <-created
	if r.err != nil {
		t.Fatal(r.err)
	}
	saved, err := readJournal(r.child.ID)
	if err != nil || saved.Branch == nil || saved.Branch.ReportBoundary != early.ID || len(saved.InheritedReports) != 1 || saved.InheritedReports[0].ID != early.ID {
		t.Fatal("publication after cut entered the new branch", saved.Branch, saved.InheritedReports, err)
	}
}

func TestBranchIncompleteFirstCommitIsInvisible(t *testing.T) {
	ws := testWorkspace(t)
	parent := savedBranchChat(t, ws, "")
	id := makeID()
	dir, err := sessionDir(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(`{"v":2,"seq":1,"events":[{"type":"session.create"`), 0600); err != nil {
		t.Fatal(err)
	}
	all, err := History(ws)
	if err != nil || len(all) != 1 || all[0].ID != parent.ID {
		t.Fatal("history exposed an incomplete child", all, err)
	}
	children, err := ListBranches(ws, parent.ID)
	if err != nil || len(children) != 0 {
		t.Fatal("branch navigation exposed an incomplete child", children, err)
	}
}
