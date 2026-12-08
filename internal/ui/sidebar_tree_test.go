package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func sidebarFamily() State {
	return State{WorkspaceSwitcher: true, ActiveWorkspace: "w", Workspaces: []Workspace{{
		ID: "w", Path: "project", ActiveChat: "p",
		Chats: []Chat{
			{ID: "p", SessionID: "root", Title: "Parent"},
			{ID: "other", Title: "Unrelated"},
			{ID: "g", SessionID: "grand", BranchParentID: "child", Title: "Grandchild"},
			{ID: "c", SessionID: "child", BranchParentID: "root", Title: "Child"},
		},
		SavedBranchChats: []Chat{{SessionID: "closed", BranchParentID: "root", Title: "Closed child"}},
	}}}
}

func TestSidebarNestedDisclosuresOnlyChangeVisibility(t *testing.T) {
	var selected []string
	var replayed []string
	m := New(sidebarFamily(), Actions{
		Select:         func(_, id string) error { selected = append(selected, id); return nil },
		ActivateBranch: func(id string) error { replayed = append(replayed, id); return nil },
	})
	m.Update(tea.WindowSizeMsg{Width: 104, Height: 25})
	ids := func() []string {
		var rows []string
		for _, it := range m.navItems() {
			rows = append(rows, it.target(m.state).chat)
		}
		return rows
	}
	want := func(expected ...string) {
		t.Helper()
		if got := ids(); !slices.Equal(got, expected) {
			t.Fatalf("tree rows %q, want %q", got, expected)
		}
	}
	want("", "p", "c", "g", "closed", "other")
	items := m.navItems()
	for i, start := range []int{4, 6, 8, 10, 8, 6} {
		_, got, _ := m.sidebarName(items[i], m.railWidth())
		if got != start {
			t.Fatalf("label in row %d starts at %d, want %d", i, got, start)
		}
	}
	m.threads["g"].pending = []Event{{RequestID: "ask"}}
	m.threads["p"].draft.insert("unsent")
	click := func(x, row int) {
		t.Helper()
		_, cmd := m.navMouse(tea.MouseMsg{X: x, Y: sidebarFirstRow + row, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		if cmd != nil {
			m.update(cmd())
		}
	}
	click(10, 3) // grandchild title
	click(6, 2)  // child disclosure
	want("", "p", "c", "closed", "other")
	if c := activeChat(m.workspace()); c.ID != "g" {
		t.Fatal("folding switched the active chat")
	}
	if row := ansi.Strip(m.sidebarRows(m.railWidth())[sidebarFirstRow+2]); !strings.Contains(row, "!") || !m.navItems()[2].hiddenActive {
		t.Fatal("folded subtree lost activity or pending approval", row)
	}
	click(4, 1) // root disclosure
	want("", "p", "other")
	click(4, 1) // independent nested disclosure stays folded
	want("", "p", "c", "closed", "other")
	click(6, 2)
	want("", "p", "c", "g", "closed", "other")
	if !slices.Equal(selected, []string{"g"}) || !slices.Equal(replayed, []string{"g"}) || !m.threads["p"].hasDraft() {
		t.Fatalf("unexpected selection %v, activation %v or draft loss", selected, replayed)
	}

	m.pointNavigator(tabRef{"w", "c"})
	key := func(k tea.KeyType) { m.navKey(tea.KeyMsg{Type: k}) }
	key(tea.KeyLeft)
	want("", "p", "c", "closed", "other")
	key(tea.KeyLeft)
	if it := m.navItems()[m.nav.cursor]; it.target(m.state).chat != "p" {
		t.Fatal("left did not select parent")
	}
	key(tea.KeyRight)
	key(tea.KeyRight)
	want("", "p", "c", "g", "closed", "other")
}

func TestBranchOpenedRevealsFoldedAncestorsAndClampsDepth(t *testing.T) {
	m := New(sidebarFamily(), Actions{})
	m.fold(0, true)
	m.nav.foldedChats = map[string]bool{"root": true, "child": true}
	s := sidebarFamily()
	s.Workspaces[0].ActiveChat = "g"
	m.update(branchOpened{state: s})
	if m.nav.folded["w"] || m.nav.foldedChats["root"] || m.nav.foldedChats["child"] || m.navItems()[m.nav.cursor].target(m.state).chat != "g" {
		t.Fatal("branch navigation left the active tab hidden")
	}
	w := m.workspace()
	parent := "grand"
	for i := 0; i < 20; i++ {
		id := fmt.Sprint(i)
		w.SavedBranchChats = append(w.SavedBranchChats, Chat{SessionID: id, BranchParentID: parent, Title: "deep topic"})
		parent = id
	}
	for _, it := range m.navItems() {
		if row := ansi.Strip(m.sidebarItem(it, 18, false)); ansi.StringWidth(row) != 18 {
			t.Fatalf("deep row overflows the narrow rail: %q", row)
		}
	}
}

func TestClosedBranchCanReopenFromTreeWithQuietActivation(t *testing.T) {
	s := sidebarFamily()
	closed := s.Workspaces[0].Chats[0]
	closed.ID = ""
	s.Workspaces[0].SavedBranchChats = append(s.Workspaces[0].SavedBranchChats, closed)
	s.Workspaces[0].Chats = s.Workspaces[0].Chats[1:]
	s.Workspaces[0].ActiveChat = "g"
	var restored, activated string
	m := New(s, Actions{
		Resume: func(w, session string) (State, error) {
			if w != "w" {
				t.Fatalf("wrong workspace %s", w)
			}
			restored = session
			return sidebarFamily(), nil
		},
		ActivateBranch: func(id string) error { activated = id; return nil },
		Activate:       func(string) error { t.Fatal("normal activation during branch navigation"); return nil },
	})
	for _, it := range m.navItems() {
		if it.ci >= 0 && m.workspace().navChat(it.ci).SessionID == "root" {
			cmd := m.openSidebarItem(it)
			if cmd == nil {
				t.Fatal("closed parent could not open")
			}
			cmd = m.update(cmd())
			if cmd == nil {
				t.Fatal("reopened tab not activated")
			}
			m.update(cmd())
			break
		}
	}
	if restored != "root" || activated != "p" {
		t.Fatal(restored, activated)
	}
}

func TestSidebarOpeningSavedBranchKeepsFamilyAndSiblingOrder(t *testing.T) {
	first := Chat{ID: "one", SessionID: "one-session", BranchParentID: "parent", Title: "Branch 10"}
	second := Chat{SessionID: "two-session", BranchParentID: "parent", Title: "Branch 2"}
	parent := Chat{SessionID: "parent", Title: "Parent"}
	s := State{ActiveWorkspace: "w", Workspaces: []Workspace{{ID: "w", ActiveChat: first.ID,
		Chats:            []Chat{first, {ID: "independent", Title: "Next root"}},
		SavedBranchChats: []Chat{parent, second},
	}}}
	m := New(s, Actions{})
	order := func() []string {
		var rows []string
		for _, it := range m.navItems() {
			if it.ci >= 0 {
				rows = append(rows, m.workspace().navChat(it.ci).Title)
			}
		}
		return rows
	}
	expected := []string{"Parent", "Branch 2", "Branch 10", "Next root"}
	if got := order(); !slices.Equal(got, expected) {
		t.Fatal(got)
	}
	second.ID, parent.ID = "new-tab", "parent-tab"
	s.Workspaces[0].Chats = append(s.Workspaces[0].Chats, second, parent)
	s.Workspaces[0].SavedBranchChats = nil
	m.apply(s)
	if got := order(); !slices.Equal(got, expected) {
		t.Fatal(got)
	}
}

func TestSidebarBranchRenameUpdatesActivePathAndSortedFocus(t *testing.T) {
	s := sidebarFamily()
	s.Workspaces[0].ActiveChat = "g"
	m := New(s, Actions{Rename: func(work, id, title string) (State, error) {
		if work != "w" || id != "c" {
			t.Fatal(work, id)
		}
		result := sidebarFamily()
		result.Workspaces[0].Chats[3].Title = title
		return result, nil
	}})
	m.update(tea.WindowSizeMsg{Width: 146, Height: 24})
	m.record(Event{ChatID: "p", Kind: "title", Text: "Incident"})
	if c := activeChat(m.workspace()); c.BranchPath != "Incident › Child › Grandchild" {
		t.Fatal("live parent title did not update active grandchild", c.BranchPath)
	}
	if got := m.workspace().SavedBranchChats[0].BranchPath; got != "Incident › Closed child" {
		t.Fatal("closed sibling kept stale parent title", got)
	}
	target := tabRef{"w", "c"}
	m.beginSidebarRename(target)
	m.insertName("Timeouts")
	m.update(m.saveName()())
	if got := m.navItems()[m.nav.cursor].target(m.state); got != target {
		t.Fatal("sorting after rename moved keyboard focus", got)
	}
	if got := ansi.Strip(m.View()); !strings.Contains(got, "Incident › Timeouts › Grandchild") {
		t.Fatal("active descendant header kept stale breadcrumb", got)
	}
}
