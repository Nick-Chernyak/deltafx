package main

import (
	"errors"

	"deltafx/internal/engine"
	"deltafx/internal/ui"
)

// The UI confirms the selected tab. The controller resolves its immutable ID
// again under the same lock used for starting turns and closing tabs.
func (a *app) deleteChat(id string) (ui.State, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w, c, err := a.info(id)
	if err != nil {
		return ui.State{}, err
	}
	if c.Session != "" && len(w.Chats) > 1 {
		sessions, err := engine.History(w.Path)
		if err != nil {
			return ui.State{}, err
		}
		owned := make(map[string]bool)
		for _, s := range sessions {
			if s.ParentID == c.Session {
				owned[s.ID] = true
			}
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
	return screenState(st), err
}
