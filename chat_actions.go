package main

import (
	"errors"

	"deltafx/internal/engine"
	"deltafx/internal/profile"
	"deltafx/internal/ui"
)

func (a *app) rename(workspace, id, title string) (ui.State, error) {
	title, err := profile.DisplayTitle(title)
	if err != nil {
		return ui.State{}, err
	}
	if id == "" {
		st, err := a.store.RenameWorkspace(workspace, title)
		return a.screenState(st), err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.ctx.Err(); err != nil {
		return ui.State{}, err
	}
	st, err := a.store.Read()
	if err != nil {
		return ui.State{}, err
	}
	w, c, found := st.FindChat(id)
	if !found || w.ID != workspace {
		return ui.State{}, errors.New("chat does not belong to this workspace")
	}
	p := a.chats[id]
	switch {
	case p != nil && (p.loading || p.working):
		return ui.State{}, errors.New("wait for the current turn to finish")
	case p != nil && p.client != nil:
		err = p.client.Rename(title)
	case c.Session != "":
		err = engine.RenameSaved(c.Session, w.Path, c.Provider, title)
	default:
		var client *engine.Client
		activeWorkspace := st.ActiveWorkspace
		if a.folderID != "" {
			activeWorkspace = a.folderID
		}
		active := activeWorkspace == w.ID && w.ActiveChat == id
		if active {
			client, err = a.open(w, &c)
		} else {
			client, err = a.openWithEmitter(w, &c, nil)
		}
		if err == nil {
			if active {
				a.chats[id] = &chatProcess{client: client}
			} else {
				defer client.Close()
			}
			err = client.Rename(title)
		}
	}
	if err != nil {
		return ui.State{}, err
	}
	if err = a.store.Rename(id, title); err != nil {
		return ui.State{}, err
	}
	st, err = a.store.Read()
	return a.screenState(st), err
}

// The UI confirms the selected tab. The controller resolves its immutable ID
// again under the same lock used for starting turns and closing tabs.
func (a *app) deleteChat(id string) (ui.State, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w, c, err := a.info(id)
	if err != nil {
		return ui.State{}, err
	}
	if c.Session != "" {
		sessions, err := engine.History(w.Path)
		if err != nil {
			return ui.State{}, err
		}
		if err := engine.CheckBranchDeletion(sessions, c.Session); err != nil {
			return ui.State{}, err
		}
		owned := make(map[string]bool)
		for _, s := range engine.OwnedSessions(sessions, c.Session) {
			owned[s.ID] = true
		}
		for _, tab := range w.Chats {
			if owned[tab.Session] {
				return ui.State{}, errors.New("close this chat's worker tabs before deleting their saved conversations")
			}
		}
	}
	if p := a.chats[id]; p != nil {
		if p.working || p.loading {
			return ui.State{}, errors.New("finish or cancel this chat's turn first")
		}
		if p.client != nil {
			p.client.Close()
		}
		delete(a.chats, id)
	}
	if c.Session != "" {
		if err := engine.DeleteSession(c.Session, w.Path); err != nil && !errors.Is(err, engine.ErrSessionMissing) {
			return ui.State{}, err
		}
	}
	st, err := a.store.Close(w.ID, id)
	return a.screenState(st), err
}
