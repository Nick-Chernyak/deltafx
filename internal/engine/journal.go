package engine

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	ID        string      `json:"id"`
	Provider  string      `json:"provider"`
	Workspace string      `json:"workspace"`
	Title     string      `json:"title"`
	Named     bool        `json:"named,omitempty"`
	Updated   time.Time   `json:"updated"`
	Model     string      `json:"model,omitempty"`
	Effort    string      `json:"effort,omitempty"`
	ParentID  string      `json:"parent,omitempty"`
	Branch    *BranchLink `json:"subsession,omitempty"`
}

var ErrSessionInUse = errors.New("this chat is open in another window")

var ErrSessionMissing = errors.New("session not found")

type journal struct {
	Summary
	CompletedTurn        *branchBoundary        `json:"completedTurn,omitempty"`
	InheritedReports     []BranchReport         `json:"inheritedReports,omitempty"`
	Native               *nativeSessionState    `json:"native,omitempty"`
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
	Usage                []usageRecord          `json:"usage,omitempty"`
	Draft                string                 `json:"-"`
	cursor               *journalCursor
	changedMessages      []int
	legacyFile           bool
}

// Claude owns the model transcript. These are local delivery receipts and
// cursors into it, separate from dfx's display and tool journal.
type nativeSessionState struct {
	SessionID        string             `json:"sessionId"`
	Started          bool               `json:"started,omitempty"`
	LastMessageID    string             `json:"lastMessageId,omitempty"`
	CompactedThrough int                `json:"compactedThrough,omitempty"`
	PendingInputs    []string           `json:"pendingInputs,omitempty"`
	UsageBaseline    *nativeTokenTotals `json:"usageBaseline,omitempty"`
}

func nativeUUID() string {
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func newNativeSession() *nativeSessionState {
	return &nativeSessionState{SessionID: nativeUUID(), UsageBaseline: &nativeTokenTotals{Thinking: new(int64)}}
}

func usesNativeClaude(provider string, parent *journal) bool {
	if provider != "claude" {
		return false
	}
	if parent != nil && parent.Provider == provider {
		return parent.Native != nil
	}
	return os.Getenv("DFX_CLAUDE_NATIVE") != "0"
}

// Choose a runtime when creating a chat. A Claude worker follows its Claude
// parent's persisted runtime even if the parent was reopened with other flags.
func initialNativeSession(provider string, parent *journal) *nativeSessionState {
	if usesNativeClaude(provider, parent) {
		return newNativeSession()
	}
	return nil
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

// The encoder writes the summary first. Reading just that header keeps the
// history picker fast even when earlier chats contain many screenshots.
func readSummary(dir, id string) (Summary, error) {
	h, err := readSessionHeader(dir, id)
	return h.Summary, err
}
func readSessionHeader(dir, id string) (sessionHead, error) {
	h, err := loadSessionHead(id)
	if !errors.Is(err, ErrSessionMissing) && !errors.Is(err, os.ErrNotExist) {
		return h, err
	}
	h = sessionHead{}
	h.Summary, err = readLegacySummary(dir, id, map[string]any{"mode": &h.Mode, "agentName": &h.AgentName, "children": &h.Children})
	return h, err
}
func readLegacySummary(dir, id string, extra map[string]any) (Summary, error) {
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
		case "subsession":
			v, ok = &s.Branch, true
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
	seen := make(map[string]bool)
	for _, e := range entries {
		id := e.Name()
		if !e.IsDir() {
			if !strings.HasSuffix(id, ".json") {
				continue
			}
			id = strings.TrimSuffix(id, ".json")
		}
		if len(id) != 24 || seen[id] {
			continue
		}
		if _, err := hex.DecodeString(id); err != nil {
			continue
		}
		seen[id] = true
		j, err := readSummary(dir, id)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrSessionMissing) {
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
	// Serialize the child check with branch creation and publication from
	// other windows, including windows that don't own the parent chat.
	treeLock, err := lockBranchWorkspace(workspace)
	if err != nil {
		return err
	}
	defer treeLock.Close()
	l, err := lockJournal(id)
	if err != nil {
		return err
	}
	defer l.Close()
	dir, _, err := journalPaths(id)
	if err != nil {
		return err
	}
	j, err := readSummary(dir, id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrSessionMissing
		}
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
		ownedSessions := OwnedSessions(sessions, id)
		if err := guardBranchDeletion(sessions, id, ownedSessions); err != nil {
			return err
		}
		var owned []string
		for _, s := range ownedSessions {
			guard, err := lockJournal(s.ID)
			if err != nil {
				return fmt.Errorf("close worker %s before deleting its parent: %w", s.ID, err)
			}
			defer guard.Close()
			locked, err := readSummary(dir, s.ID)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if locked.ParentID == s.ParentID && strings.EqualFold(locked.Workspace, workspace) {
				owned = append(owned, s.ID)
			}
		}
		// Preflight every lock before removing any files. Keep the parent on
		// any I/O failure, so an explicit retry can finish the remainder.
		for i := len(owned) - 1; i >= 0; i-- {
			if err := removeSessionFiles(owned[i]); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return removeSessionFiles(id)
}
