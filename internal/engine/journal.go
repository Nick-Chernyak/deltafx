package engine

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"deltafx/internal/conversation"
	"deltafx/internal/profile"
)

type Summary struct {
	ID        string    `json:"id"`
	Provider  string    `json:"provider"`
	Workspace string    `json:"workspace"`
	Title     string    `json:"title"`
	Updated   time.Time `json:"updated"`
	Model     string    `json:"model,omitempty"`
	Effort    string    `json:"effort,omitempty"`
	ParentID  string    `json:"parent,omitempty"`
}

var ErrSessionInUse = errors.New("this chat is open in another window")

var ErrSessionMissing = errors.New("session not found")

type journal struct {
	Summary
	WorkerProfile        *workerProfile         `json:"workerProfile,omitempty"`
	AgentMail            []string               `json:"agentMail,omitempty"`
	AgentInstructions    string                 `json:"agentInstructions,omitempty"`
	AgentName            string                 `json:"agentName,omitempty"`
	AgentStatus          string                 `json:"agentStatus,omitempty"`
	AgentResult          string                 `json:"agentResult,omitempty"`
	AgentCallID          string                 `json:"agentCallId,omitempty"`
	Children             map[string]string      `json:"children,omitempty"`
	Version              int                    `json:"version"`
	Mode                 string                 `json:"mode,omitempty"`
	Messages             []conversation.Message `json:"messages"`
	Checkpoint           *checkpoint            `json:"checkpoint,omitempty"`
	ReplayOmittedThrough int                    `json:"replayOmittedThrough,omitempty"`
	Changes              []fileChange           `json:"changes,omitempty"`
}

func ProfileDir() (string, error) { return profile.Dir() }
func makeID() string              { var b [12]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func journalPaths(id string) (string, string, error) {
	if len(id) != 24 {
		return "", "", errors.New("invalid Δf session ID")
	}
	if _, err := hex.DecodeString(id); err != nil {
		return "", "", errors.New("invalid Δf session ID")
	}
	root, err := ProfileDir()
	if err != nil {
		return "", "", err
	}
	dir := filepath.Join(root, "sessions")
	return dir, filepath.Join(dir, id+".json"), nil
}
func lockJournal(id string) (*os.File, error) {
	dir, path, err := journalPaths(id)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{}); err != nil {
		f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, ErrSessionInUse
		}
		return nil, fmt.Errorf("lock saved chat: %w", err)
	}
	return f, nil
}
func openJournalReader(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}
func readJournal(id string) (journal, error) {
	_, p, err := journalPaths(id)
	if err != nil {
		return journal{}, err
	}
	f, err := openJournalReader(p)
	if errors.Is(err, os.ErrNotExist) {
		return journal{}, ErrSessionMissing
	}
	if err != nil {
		return journal{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return journal{}, err
	}
	var j journal
	if err = json.Unmarshal(data, &j); err != nil {
		return j, err
	}
	if j.Version != 1 || j.ID != id {
		return j, errors.New("unsupported session file")
	}
	switch j.Mode {
	case "":
		// Old journals used manual approval before recording the mode.
		j.Mode = "ask"
	case "ask", "auto", "read-only":
	default:
		return j, errors.New("unsupported saved permission mode")
	}
	return j, nil
}
func saveJournal(j *journal) error {
	dir, p, err := journalPaths(j.ID)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".save-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	j.Updated = time.Now().UTC()
	err = json.NewEncoder(f).Encode(j)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return profile.Replace(f.Name(), p)
}

// The encoder writes the summary first. Reading just that header keeps the
// history picker fast even when earlier chats contain many screenshots.
func readSummary(dir, id string) (Summary, error) {
	return readSessionHeader(dir, id, nil)
}
func readSessionHeader(dir, id string, extra map[string]any) (Summary, error) {
	var s Summary
	f, err := openJournalReader(filepath.Join(dir, id+".json"))
	if err != nil {
		return s, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	if _, err = d.Token(); err != nil {
		return s, err
	}
	fields := map[string]any{"id": &s.ID, "provider": &s.Provider, "workspace": &s.Workspace, "title": &s.Title, "updated": &s.Updated}
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return s, err
		}
		key, ok := k.(string)
		if !ok || key == "messages" {
			break
		}
		v, ok := fields[key]
		switch key {
		case "parent":
			v, ok = &s.ParentID, true
		case "model":
			v, ok = &s.Model, true
		case "effort":
			v, ok = &s.Effort, true
		}
		if !ok {
			v, ok = extra[key]
		}
		if !ok {
			var discard json.RawMessage
			v = &discard
		}
		if err = d.Decode(v); err != nil {
			return s, err
		}
		delete(fields, key)
	}
	if len(fields) > 0 || s.ID != id {
		return s, errors.New("invalid session header")
	}
	return s, nil
}

func History(workspace string) ([]Summary, error) {
	root, err := ProfileDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, "sessions")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var result []Summary
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		j, err := readSummary(dir, strings.TrimSuffix(e.Name(), ".json"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read session %s: %w", e.Name(), err)
		}
		if workspace == "" || strings.EqualFold(filepath.Clean(j.Workspace), filepath.Clean(workspace)) {
			result = append(result, j)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Updated.After(result[j].Updated) })
	return result, nil
}

// OwnedSessions returns worker descendants, including closed names, parent first.
func OwnedSessions(sessions []Summary, id string) []Summary {
	byParent := make(map[string][]Summary)
	for _, s := range sessions {
		if s.ParentID != "" {
			byParent[s.ParentID] = append(byParent[s.ParentID], s)
		}
	}
	seen := map[string]bool{id: true}
	var owned []Summary
	queue := []string{id}
	for len(queue) > 0 {
		children := byParent[queue[0]]
		queue = queue[1:]
		for _, child := range children {
			if !seen[child.ID] {
				seen[child.ID] = true
				owned = append(owned, child)
				queue = append(queue, child.ID)
			}
		}
	}
	return owned
}

func DeleteSession(id, workspace string) error {
	l, err := lockJournal(id)
	if err != nil {
		return err
	}
	defer l.Close()
	j, err := readJournal(id)
	if err != nil {
		return err
	}
	if !strings.EqualFold(j.Workspace, workspace) {
		return errors.New("session belongs to a different workspace")
	}
	{
		// Closed workers disappear from the parent's live registry. Their
		// immutable parent in each journal also covers those older workers.
		sessions, err := History(workspace)
		if err != nil {
			return err
		}
		var owned []string
		for _, s := range OwnedSessions(sessions, id) {
			guard, err := lockJournal(s.ID)
			if err != nil {
				return fmt.Errorf("close worker %s before deleting its parent: %w", s.ID, err)
			}
			defer guard.Close()
			dir, p, err := journalPaths(s.ID)
			if err != nil {
				return err
			}
			locked, err := readSummary(dir, s.ID)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if locked.ParentID == s.ParentID && strings.EqualFold(locked.Workspace, workspace) {
				owned = append(owned, p)
			}
		}
		// Preflight every lock before removing any files. Keep the parent on
		// any I/O failure, so an explicit retry can finish the remainder.
		for i := len(owned) - 1; i >= 0; i-- {
			if err := os.Remove(owned[i]); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	_, p, _ := journalPaths(id)
	return os.Remove(p)
}
