// Package catalog stores workspace tabs and references to durable chat journals.
package catalog

import (
	"crypto/rand"
	"deltafx/internal/profile"
	"deltafx/internal/providers"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type Chat struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Title    string `json:"title"`
	Session  string `json:"session,omitempty"`
	Pending  bool   `json:"pending,omitempty"`
	Legacy   string `json:"fxSession,omitempty"`
}

// ImportTabs copies Nook's tab order once. Old transcripts are read on demand
// and get new Δf session IDs. Original files remain available to Nook.
func (s *Store) ImportTabs(source string) error {
	if _, err := os.Stat(filepath.Join(s.dir, "tabs.json")); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	b, err := os.ReadFile(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var old State
	if err = json.Unmarshal(b, &old); err != nil {
		return fmt.Errorf("read previous tabs: %w", err)
	}
	if old.Version != 1 {
		return errors.New("unsupported previous tabs")
	}
	for i := range old.Workspaces {
		for j := range old.Workspaces[i].Chats {
			c := &old.Workspaces[i].Chats[j]
			c.Legacy, c.Session, c.Pending = c.Session, "", false
		}
	}
	_, err = s.edit(func(st *State) error {
		if len(st.Workspaces) == 0 {
			*st = old
		}
		return nil
	})
	return err
}

type Workspace struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	Title      string `json:"title,omitempty"`
	ActiveChat string `json:"activeChat"`
	Chats      []Chat `json:"chats"`
}

func (s *Store) RenameWorkspace(id, title string) (State, error) {
	title, err := profile.DisplayTitle(title)
	if err != nil {
		return State{}, err
	}
	return s.edit(func(st *State) error {
		for i := range st.Workspaces {
			if st.Workspaces[i].ID == id {
				st.Workspaces[i].Title = title
				return nil
			}
		}
		return errors.New("workspace not found")
	})
}

type State struct {
	Version         int               `json:"version"`
	ActiveWorkspace string            `json:"activeWorkspace"`
	Workspaces      []Workspace       `json:"workspaces"`
	ClosedTitles    map[string]string `json:"closedWorkspaceTitles,omitempty"`
}

func (s State) FindChat(id string) (Workspace, Chat, bool) {
	for _, w := range s.Workspaces {
		for _, c := range w.Chats {
			if c.ID == id {
				return w, c, true
			}
		}
	}
	return Workspace{}, Chat{}, false
}

type Store struct {
	dir string
	mu  sync.Mutex
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return &Store{dir: dir}, nil
}

func (s *Store) Read() (State, error) {
	return s.edit(nil)
}

func (s *Store) readFile() (State, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, "tabs.json"))
	if errors.Is(err, os.ErrNotExist) {
		return State{Version: 1}, nil
	}
	if err != nil {
		return State{}, err
	}
	var state State
	if err := json.Unmarshal(raw, &state); err != nil {
		return State{}, fmt.Errorf("read tabs.json: %w", err)
	}
	if state.Version != 1 {
		return State{}, fmt.Errorf("unsupported tabs.json version %d", state.Version)
	}
	return state, nil
}

// Reload under the file lock so separate Δf windows can update different tabs.
// Readers take the same lock because Windows can reject a rename over an open file.
func (s *Store) edit(change func(*State) error) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lock, err := os.OpenFile(filepath.Join(s.dir, "tabs.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return State{}, err
	}
	defer lock.Close()
	if err := lockFile(lock); err != nil {
		return State{}, err
	}
	state, err := s.readFile()
	if err != nil {
		return State{}, err
	}
	if change == nil {
		return state, nil
	}
	if err := change(&state); err != nil {
		return State{}, err
	}
	buf, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return State{}, err
	}
	f, err := os.CreateTemp(s.dir, "tabs-*.tmp")
	if err != nil {
		return State{}, err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(buf, '\n')); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return State{}, err
	}
	if closeErr != nil {
		return State{}, closeErr
	}
	if err = profile.Replace(f.Name(), filepath.Join(s.dir, "tabs.json")); err != nil {
		return State{}, err
	}
	return state, nil
}

func newID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func validProvider(p string) bool { return providers.IsProviderRef(p) }

func (s *Store) Workspace(path, provider string) (State, error) {
	if !validProvider(provider) {
		return State{}, errors.New("choose Claude or Codex")
	}
	if strings.TrimSpace(path) == "" {
		return State{}, errors.New("enter a project directory")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return State{}, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return State{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return State{}, err
	}
	if !info.IsDir() {
		return State{}, errors.New("choose a directory for the workspace")
	}
	return s.edit(func(st *State) error {
		for _, w := range st.Workspaces {
			if strings.EqualFold(w.Path, abs) {
				st.ActiveWorkspace = w.ID
				return nil
			}
		}
		chat := Chat{ID: newID(), Provider: provider, Title: "New chat"}
		w := Workspace{ID: newID(), Path: abs, ActiveChat: chat.ID, Chats: []Chat{chat}}
		for path, title := range st.ClosedTitles {
			if strings.EqualFold(path, abs) {
				w.Title = title
				delete(st.ClosedTitles, path)
				break
			}
		}
		st.Workspaces = append(st.Workspaces, w)
		st.ActiveWorkspace = w.ID
		return nil
	})
}

func (s *Store) NewChat(workspace, provider string) (State, error) {
	if !validProvider(provider) {
		return State{}, errors.New("choose Claude or Codex")
	}
	return s.edit(func(st *State) error {
		for i := range st.Workspaces {
			w := &st.Workspaces[i]
			if w.ID == workspace {
				c := Chat{ID: newID(), Provider: provider, Title: "New chat"}
				w.Chats = append(w.Chats, c)
				w.ActiveChat = c.ID
				st.ActiveWorkspace = w.ID
				return nil
			}
		}
		return errors.New("workspace not found")
	})
}

func (s *Store) Select(workspace, chat string) error {
	_, err := s.edit(func(st *State) error {
		for i := range st.Workspaces {
			w := &st.Workspaces[i]
			if w.ID != workspace {
				continue
			}
			if chat == "" && len(w.Chats) == 0 {
				st.ActiveWorkspace = workspace
				return nil
			}
			for _, c := range w.Chats {
				if c.ID == chat {
					st.ActiveWorkspace = workspace
					w.ActiveChat = chat
					return nil
				}
			}
		}
		return errors.New("chat not found")
	})
	return err
}

// Claim serializes the first write from multiple windows opening the same tab.
// The creator only runs after the current on-disk tab has been rechecked.
func (s *Store) Claim(id string, create func() (string, error)) (string, error) {
	var session string
	err := s.changeChat(id, func(c *Chat) error {
		session = c.Session
		if session != "" {
			return nil
		}
		if c.Legacy != "" {
			return errors.New("legacy chat needs importing")
		}
		var err error
		session, err = create()
		if err != nil {
			return err
		}
		c.Session, c.Pending = session, true
		return nil
	})
	return session, err
}

func (s *Store) Bind(id, session string) error {
	return s.changeChat(id, func(c *Chat) error {
		if session == "" || (c.Session != "" && c.Session != session) {
			return errors.New("chat is already open with a different saved session")
		}
		c.Session = session
		c.Legacy = ""
		c.Pending = true
		return nil
	})
}

// Forget a provisional ID only after proving that the journal is missing.
func (s *Store) ForgetPending(id, session string) error {
	return s.changeChat(id, func(c *Chat) error {
		if !c.Pending || c.Session != session {
			return errors.New("saved session reference has changed")
		}
		c.Pending = false
		c.Session = ""
		return nil
	})
}

func (s *Store) Name(id, title string) error {
	return s.changeChat(id, func(c *Chat) error {
		c.Pending = false
		if c.Title == "New chat" {
			c.Title = title
		}
		return nil
	})
}

func (s *Store) ResetChat(id, session string) error {
	return s.changeChat(id, func(c *Chat) error {
		if c.Session != session {
			return errors.New("the saved session changed")
		}
		c.Session, c.Title, c.Pending = "", "New chat", false
		return nil
	})
}
func (s *Store) Rename(id, title string) error {
	return s.changeChat(id, func(c *Chat) error {
		c.Title, c.Pending = title, false
		return nil
	})
}
func (s *Store) Resume(workspace, id, provider, title string) (State, error) {
	if id == "" || !validProvider(provider) {
		return State{}, errors.New("invalid saved chat")
	}
	return s.edit(func(st *State) error {
		for i := range st.Workspaces {
			w := &st.Workspaces[i]
			if w.ID != workspace {
				continue
			}
			for _, c := range w.Chats {
				if c.Session == id {
					w.ActiveChat = c.ID
					st.ActiveWorkspace = w.ID
					return nil
				}
			}
			c := Chat{ID: newID(), Provider: provider, Title: title, Session: id}
			w.Chats = append(w.Chats, c)
			w.ActiveChat = c.ID
			st.ActiveWorkspace = w.ID
			return nil
		}
		return errors.New("workspace not found")
	})
}

// Close removes local tab references. Transcripts stay in the session store.
func (s *Store) Close(workspace, chat string) (State, error) {
	return s.edit(func(st *State) error {
		for i := range st.Workspaces {
			w := &st.Workspaces[i]
			if w.ID != workspace {
				continue
			}
			if chat == "" {
				if w.Title != "" {
					if st.ClosedTitles == nil {
						st.ClosedTitles = make(map[string]string)
					}
					st.ClosedTitles[w.Path] = w.Title
				}
				st.Workspaces = append(st.Workspaces[:i], st.Workspaces[i+1:]...)
				if st.ActiveWorkspace == workspace {
					st.ActiveWorkspace = ""
					if len(st.Workspaces) > 0 {
						st.ActiveWorkspace = st.Workspaces[min(i, len(st.Workspaces)-1)].ID
					}
				}
				return nil
			}
			for j, c := range w.Chats {
				if c.ID != chat {
					continue
				}
				w.Chats = append(w.Chats[:j], w.Chats[j+1:]...)
				if w.ActiveChat == chat {
					w.ActiveChat = ""
					if len(w.Chats) > 0 {
						w.ActiveChat = w.Chats[min(j, len(w.Chats)-1)].ID
					}
				}
				return nil
			}
			return errors.New("chat not found")
		}
		return errors.New("workspace not found")
	})
}

func (s *Store) changeChat(id string, change func(*Chat) error) error {
	_, err := s.edit(func(st *State) error {
		for i := range st.Workspaces {
			for j := range st.Workspaces[i].Chats {
				c := &st.Workspaces[i].Chats[j]
				if c.ID == id {
					return change(c)
				}
			}
		}
		return errors.New("chat not found")
	})
	return err
}
