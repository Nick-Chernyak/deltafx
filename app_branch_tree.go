package main

import (
	"strings"

	"deltafx/internal/catalog"
	"deltafx/internal/engine"
	"deltafx/internal/ui"
)

// Collect journal headers once per catalog snapshot. Drawing and toggling the
// sidebar then need only the in-memory state, even in a long conversation.
func sidebarSessions(st catalog.State) map[string][]engine.Summary {
	filter := ""
	if len(st.Workspaces) == 1 {
		filter = st.Workspaces[0].Path
	}
	rows, err := engine.History(filter)
	if err != nil {
		// A damaged unrelated history entry must not flatten healthy open tabs.
		seen := map[string]bool{}
		for _, w := range st.Workspaces {
			for _, c := range w.Chats {
				if c.Session == "" {
					continue
				}
				trail, _ := engine.BranchTrail(w.Path, c.Session)
				for _, s := range trail {
					if !seen[s.ID] {
						seen[s.ID] = true
						rows = append(rows, s)
					}
				}
			}
		}
	}
	grouped := make(map[string][]engine.Summary)
	for _, s := range rows {
		key := strings.ToLower(s.Workspace)
		grouped[key] = append(grouped[key], s)
	}
	return grouped
}

func populateBranchTree(w *ui.Workspace, summaries []engine.Summary) {
	byID := make(map[string]engine.Summary, len(summaries))
	children := map[string][]engine.Summary{}
	for _, s := range summaries {
		byID[s.ID] = s
		if s.Branch != nil {
			children[s.Branch.ParentID] = append(children[s.Branch.ParentID], s)
		}
	}
	if len(children) == 0 {
		return
	}
	open := make(map[string]*ui.Chat)
	for i := range w.Chats {
		if c := &w.Chats[i]; c.SessionID != "" {
			open[c.SessionID] = c
		}
	}
	visited := map[string]bool{}
	var visit func(engine.Summary, string)
	visit = func(s engine.Summary, path string) {
		if visited[s.ID] {
			return
		}
		visited[s.ID] = true
		c := open[s.ID]
		if c == nil {
			w.SavedBranchChats = append(w.SavedBranchChats, ui.Chat{SessionID: s.ID, Title: s.Title, Provider: s.Provider})
			c = &w.SavedBranchChats[len(w.SavedBranchChats)-1]
		} else if s.Named {
			// A tab in another window can still cache the title from before a rename.
			c.Title = s.Title
		}
		if s.Branch != nil {
			c.BranchParentID = s.Branch.ParentID
			path += " › " + s.Title
			c.BranchPath = path
		} else {
			path = s.Title
		}
		for _, child := range children[s.ID] {
			visit(child, path)
		}
	}
	for _, tab := range w.Chats {
		s, ok := byID[tab.SessionID]
		if !ok || visited[s.ID] || (s.Branch == nil && len(children[s.ID]) == 0) {
			continue
		}
		// Only families with an open tab belong in the sidebar. A closed
		// ancestor becomes navigable when one of its descendants stays open.
		for steps := 0; s.Branch != nil && steps < len(summaries); steps++ {
			s, ok = byID[s.Branch.ParentID]
			if !ok {
				break
			}
		}
		if ok && s.Branch == nil {
			visit(s, "")
		}
	}
}
