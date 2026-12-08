package engine

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"deltafx/internal/profile"
	"golang.org/x/sys/windows"
)

const (
	BranchOpen      = "open"
	BranchWaiting   = "waiting"
	BranchCompleted = "completed"
)

// BranchLink is immutable provenance in the child's session.create event.
// Worker ownership uses Summary.ParentID and is independent of this link.
type BranchLink struct {
	ParentID       string `json:"parentId"`
	Name           string `json:"name"`
	MessageCount   int    `json:"messageCount"`
	NativeCursor   string `json:"nativeCursor,omitempty"`
	ReportBoundary string `json:"reportBoundary,omitempty"`
}

type BranchReport struct {
	ID         string    `json:"id"`
	SourceID   string    `json:"sourceId"`
	SourceName string    `json:"sourceName"`
	ParentID   string    `json:"parentId"`
	Status     string    `json:"status"`
	Text       string    `json:"text"`
	At         time.Time `json:"at"`
	Deleted    bool      `json:"-"` // Resolved from source existence when reading.
}

type BranchInfo struct {
	Summary                Summary
	Name, ParentID, Status string
	Latest                 *BranchReport
}

func NewBranchReportID() string { return makeID() }

// Relationship operations use a separate cross-process lock. A parent may
// keep its chat writer lease for the lifetime of an open tab.
func lockBranchWorkspace(workspace string) (*os.File, error) {
	dir, err := ProfileDir()
	if err != nil {
		return nil, err
	}
	dir = filepath.Join(dir, "branch-locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	key := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(workspace))))
	f, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("%x.lock", key)), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{}); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func branchSummary(workspace, id string) (Summary, error) {
	dir, _, err := journalPaths(id)
	if err != nil {
		return Summary{}, err
	}
	s, err := readSummary(dir, id)
	if errors.Is(err, os.ErrNotExist) {
		return Summary{}, ErrSessionMissing
	}
	if err == nil && !strings.EqualFold(filepath.Clean(s.Workspace), filepath.Clean(workspace)) {
		return Summary{}, errors.New("session belongs to a different workspace")
	}
	return s, err
}

func BranchParent(workspace, childID string) (Summary, error) {
	child, err := branchSummary(workspace, childID)
	if err != nil {
		return Summary{}, err
	}
	if child.Branch == nil {
		return Summary{}, errors.New("this chat has no parent branch")
	}
	return branchSummary(workspace, child.Branch.ParentID)
}

// BranchTrail reads only the headers on this chat's path. An ordinary chat
// has no breadcrumb. The first summary in a breadcrumb is the independent root.
func BranchTrail(workspace, id string) ([]Summary, error) {
	var trail []Summary
	seen := map[string]bool{}
	for {
		if seen[id] {
			return nil, errors.New("cycle in saved subsession links")
		}
		seen[id] = true
		s, err := branchSummary(workspace, id)
		if err != nil {
			return nil, err
		}
		if s.Branch == nil && len(trail) == 0 {
			return nil, nil
		}
		trail = append(trail, s)
		if s.Branch == nil {
			slices.Reverse(trail)
			return trail, nil
		}
		id = s.Branch.ParentID
	}
}

func ListBranches(workspace, parentID string) ([]BranchInfo, error) {
	if _, err := branchSummary(workspace, parentID); err != nil {
		return nil, err
	}
	sessions, err := History(workspace)
	if err != nil {
		return nil, err
	}
	reports, _, err := readBranchInbox(parentID)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]*BranchReport)
	for i := range reports {
		latest[reports[i].SourceID] = &reports[i]
	}
	var children []BranchInfo
	for _, s := range sessions {
		if s.Branch != nil && s.Branch.ParentID == parentID {
			info := BranchInfo{Summary: s, Name: s.Branch.Name, ParentID: parentID, Status: BranchOpen, Latest: latest[s.ID]}
			if info.Latest != nil {
				info.Status = info.Latest.Status
			}
			children = append(children, info)
		}
	}
	slices.SortFunc(children, func(a, b BranchInfo) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return children, nil
}

func withBranchCreation(workspace, parentID, name string, create func(string, []BranchReport) (Summary, error)) (Summary, error) {
	name, err := profile.DisplayTitle(name)
	if err != nil {
		return Summary{}, err
	}
	reports, err := branchCreationSnapshot(workspace, parentID, name)
	if err != nil {
		return Summary{}, err
	}
	// CreateSubsession holds the parent's lifetime writer lease and its
	// client mutex through the child's first commit. A competing delete or
	// same-parent create cannot win here. Release the workspace lock before
	// Claude forks so an independent publication can commit in the meantime.
	return create(name, reports)
}

func branchCreationSnapshot(workspace, parentID, name string) ([]BranchReport, error) {
	lock, err := lockBranchWorkspace(workspace)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if _, err := branchSummary(workspace, parentID); err != nil {
		return nil, err
	}
	sessions, err := History(workspace)
	if err != nil {
		return nil, err
	}
	for _, s := range sessions {
		if s.Branch != nil && s.Branch.ParentID == parentID && strings.EqualFold(s.Branch.Name, name) {
			return nil, fmt.Errorf("a branch named %q already exists here", s.Branch.Name)
		}
	}
	return BranchReports(workspace, parentID)
}

// CheckBranchDeletion lets the TUI explain a refusal before closing its
// current client. DeleteSession repeats this check with the workspace locked.
func CheckBranchDeletion(sessions []Summary, id string) error {
	return guardBranchDeletion(sessions, id, OwnedSessions(sessions, id))
}

func guardBranchDeletion(sessions []Summary, id string, owned []Summary) error {
	removing := map[string]bool{id: true}
	for _, s := range owned {
		removing[s.ID] = true
	}
	var names []string
	for _, s := range sessions {
		if s.Branch != nil && removing[s.Branch.ParentID] {
			names = append(names, s.Branch.Name)
		}
	}
	if len(names) != 0 {
		slices.Sort(names)
		return fmt.Errorf("delete the child branches first: %s", strings.Join(names, ", "))
	}
	return nil
}

type branchPublication struct {
	BranchReport
	Commit string `json:"commit"`
}

// Confirmed publications belong to the recipient. This separate event stream
// can be appended without opening its model runtime or acquiring its chat
// writer lease. A child can be deleted without removing its publications.
func readBranchInbox(parentID string) ([]BranchReport, journalCursor, error) {
	var cursor journalCursor
	dir, err := sessionDir(parentID)
	if err != nil {
		return nil, cursor, err
	}
	f, err := openJournalReader(filepath.Join(dir, "branch-inbox", "events.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, cursor, nil
	}
	if err != nil {
		return nil, cursor, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, cursor, err
	}
	reader := bufio.NewReader(io.NewSectionReader(f, 0, st.Size()))
	var reports []BranchReport
	for {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return reports, cursor, nil // commitRecord can repair an unterminated tail.
		}
		if err != nil {
			return nil, cursor, err
		}
		var event branchPublication
		if err := json.Unmarshal(line, &event); err != nil {
			return nil, cursor, err
		}
		if event.ParentID != parentID || event.ID != event.Commit || len(event.ID) != 24 {
			return nil, cursor, errors.New("invalid branch publication")
		}
		if _, _, err := journalPaths(event.SourceID); err != nil {
			return nil, cursor, err
		}
		reports = append(reports, event.BranchReport)
		cursor.Offset += int64(len(line))
		cursor.Seq++
		cursor.Commit = event.Commit
	}
}

func BranchReports(workspace, parentID string) ([]BranchReport, error) {
	reports, _, err := readBranchInbox(parentID)
	if err != nil || len(reports) == 0 {
		return nil, err
	}
	if _, err := branchSummary(workspace, parentID); err != nil {
		return nil, err
	}
	deleted := make(map[string]bool)
	for i, r := range reports {
		gone, checked := deleted[r.SourceID]
		if !checked {
			_, err := os.Stat(sessionTranscript(r.SourceID))
			gone = errors.Is(err, os.ErrNotExist)
			if err != nil && !gone {
				return nil, err
			}
			deleted[r.SourceID] = gone
		}
		reports[i].Deleted = gone
	}
	return reports, nil
}

func PublishBranchReport(workspace, childID, id, status, text string) (BranchReport, error) {
	var report BranchReport
	if _, _, err := journalPaths(id); err != nil {
		return report, errors.New("invalid branch publication ID")
	}
	switch status {
	case BranchOpen, BranchWaiting, BranchCompleted:
	default:
		return report, errors.New("invalid branch status")
	}
	text = strings.TrimSpace(text)
	if text == "" || !utf8.ValidString(text) {
		return report, errors.New("enter a branch report")
	}
	lock, err := lockBranchWorkspace(workspace)
	if err != nil {
		return report, err
	}
	defer lock.Close()
	child, err := branchSummary(workspace, childID)
	if err != nil {
		return report, err
	}
	if child.Branch == nil {
		return report, errors.New("this chat has no parent branch")
	}
	parentID := child.Branch.ParentID
	if _, err := branchSummary(workspace, parentID); err != nil {
		return report, err
	}
	reports, cursor, err := readBranchInbox(parentID)
	if err != nil {
		return report, err
	}
	for _, existing := range reports {
		if existing.ID == id {
			if existing.SourceID != childID || existing.Text != text || existing.Status != status {
				return report, errors.New("branch publication ID already used for a different report")
			}
			return existing, nil
		}
	}
	report = BranchReport{ID: id, SourceID: childID, SourceName: child.Branch.Name, ParentID: parentID, Text: text, Status: status, At: time.Now().UTC()}
	frame, err := json.Marshal(branchPublication{report, id})
	if err != nil {
		return BranchReport{}, err
	}
	dir, err := sessionDir(parentID)
	if err != nil {
		return BranchReport{}, err
	}
	inbox := filepath.Join(dir, "branch-inbox")
	if err := os.MkdirAll(inbox, 0700); err != nil {
		return BranchReport{}, err
	}
	if _, err := commitRecord(inbox, &cursor, append(frame, '\n'), true); err != nil {
		return BranchReport{}, err
	}
	return report, nil
}
