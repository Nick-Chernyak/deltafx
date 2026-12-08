package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"
)

// The provider cursor may move several times during a single human turn.
// Only an accepted terminal result advances the subsession fork point.
type branchBoundary struct {
	Messages     int    `json:"messages"`
	NativeCursor string `json:"nativeCursor,omitempty"`
}

func (c *Client) completeBranchTurn() error {
	b := branchBoundary{Messages: len(c.j.Messages)}
	next := c.j
	next.CompletedTurn = &b
	if err := saveJournal(&next); err != nil {
		return err
	}
	c.j = next
	return nil
}

func (c *Client) canAdvanceBranchCompact() bool {
	b, err := c.j.branchPoint()
	// A manual compact after an interrupted turn includes the partial tail.
	return err == nil && b.Messages == len(c.j.Messages)
}

func (j *journal) branchPoint() (branchBoundary, error) {
	if b := j.CompletedTurn; b != nil && b.Messages >= 0 && b.Messages <= len(j.Messages) {
		return *b, nil
	}
	if j.Native != nil && len(j.Messages) != 0 {
		return j.legacyNativeBranchPoint()
	}
	// Older dfx versions didn't store an explicit turn boundary. Walk whole
	// turns back to a terminal assistant answer; a tool or interrupted tail
	// can't establish a successful turn.
	for end := len(j.Messages); end > 0; {
		m := j.Messages[end-1]
		if m.Role == "assistant" && m.Outcome == "" && len(m.Calls) == 0 {
			return branchBoundary{Messages: end}, nil
		}
		end--
		for end > 0 && !j.Messages[end].StartsTurn() {
			end--
		}
	}
	return branchBoundary{}, nil
}

// In older native journals text and tool events could already be durable
// when Stop interrupted Claude. Only a successful result is evidence of a
// completed turn. Reuse the validated log reader to find its exact cursor.
func (j *journal) legacyNativeBranchPoint() (branchBoundary, error) {
	dir, err := sessionDir(j.ID)
	if err != nil {
		return branchBoundary{}, err
	}
	f, err := openJournalReader(filepath.Join(dir, "events.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return branchBoundary{}, errors.New("the saved chat has no verified Claude turn boundary; complete a turn before creating a subsession")
	}
	if err != nil {
		return branchBoundary{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return branchBoundary{}, err
	}
	var b branchBoundary
	var last string
	var count int
	found := false
	_, err = replayEventPrefix(f, info.Size(), &journalCursor{ID: j.ID}, journalUsage, func(_ *journalCursor, r eventRecord) (int, bool) {
		for _, op := range r.Events {
			if raw := op.Set["native"]; len(raw) != 0 {
				var n nativeSessionState
				if json.Unmarshal(raw, &n) == nil {
					last = n.LastMessageID
				}
			}
			switch op.Type {
			case "message.append", "assistant.commit":
				count++
			case "model_call":
				if op.Usage != nil && op.Usage.Native {
					found = true
					if op.Usage.Outcome == "completed" && (op.Usage.Purpose == "turn" || b.Messages == count && op.Usage.Purpose == "native compact") {
						b = branchBoundary{Messages: count, NativeCursor: last}
					}
				}
			}
		}
		return 0, false
	})
	if err != nil {
		return branchBoundary{}, err
	}
	if !found || b.Messages > 0 && b.NativeCursor == "" {
		return branchBoundary{}, errors.New("the saved chat has no verified Claude turn boundary; complete a turn before creating a subsession")
	}
	return b, nil
}

// CreateSubsession takes one snapshot of published reports and the last
// completed turn. The new journal's first commit contains its entire link and
// initial context. An empty name selects an available numbered sibling name.
// Writing the fork never runs a conversation turn.
func (c *Client) CreateSubsession(name string) (Summary, error) {
	return c.createSubsession(name, providers.NativeFork)
}

func (c *Client) createSubsession(name string, fork func(context.Context, string, string, string) (string, error)) (Summary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.done != nil {
		return Summary{}, errors.New("wait for the active turn to finish, or stop it before creating a subsession")
	}
	if c.j.ParentID != "" || c.j.WorkerProfile != nil {
		return Summary{}, errors.New("create subsessions in a user chat; this chat is a managed worker")
	}
	b, err := c.j.branchPoint()
	if err != nil {
		return Summary{}, err
	}
	return withBranchCreation(c.j.Workspace, c.ID, name, func(name string, reports []BranchReport) (Summary, error) {
		j := c.j
		if b.Messages < len(j.Messages) {
			var err error
			j, _, err = forkPrefix(c.ID, b.Messages, time.Time{})
			if err != nil {
				return Summary{}, err
			}
		}
		if j.Native != nil {
			n := *j.Native
			n.LastMessageID = b.NativeCursor
			j.Native = &n
			if err := j.forkNative(fork); err != nil {
				return Summary{}, err
			}
		}
		j.ID, j.Title, j.Named = makeID(), name, true
		j.Branch = &BranchLink{ParentID: c.ID, Name: name, MessageCount: b.Messages, NativeCursor: b.NativeCursor}
		if len(reports) > 0 {
			j.Branch.ReportBoundary = reports[len(reports)-1].ID
		}
		j.CompletedTurn = &b
		j.InheritedReports = missingBranchReports(c.j.InheritedReports, reports, j.Messages)
		// Permissions and model selection reflect the current parent settings
		// even when the conversational prefix predates an interrupted turn.
		j.Mode, j.Model, j.Effort = c.j.Mode, c.j.Model, c.j.Effort
		j.Changes, j.Usage, j.Children, j.AgentMail = nil, nil, nil, nil
		j.Draft, j.cursor, j.changedMessages, j.legacyFile = "", nil, nil, false
		if j.Checkpoint != nil && j.Checkpoint.Through > len(j.Messages) {
			j.Checkpoint = nil
		}
		j.ReplayOmittedThrough = min(j.ReplayOmittedThrough, len(j.Messages))
		if err := saveJournal(&j); err != nil {
			return Summary{}, err
		}
		return j.Summary, nil
	})
}

func missingBranchReports(inherited, direct []BranchReport, messages []conversation.Message) []BranchReport {
	if len(inherited)+len(direct) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	for _, m := range messages {
		for _, id := range m.ReportIDs {
			seen[id] = true
		}
	}
	var missing []BranchReport
	for _, group := range [][]BranchReport{inherited, direct} {
		for _, r := range group {
			if !seen[r.ID] {
				seen[r.ID] = true
				missing = append(missing, r)
			}
		}
	}
	return missing
}

// A publication is carried by a real user's next prompt. Storing its IDs on
// that same message makes consumption and the accepted input one journal event.
func (c *Client) attachBranchReports(m *conversation.Message) (string, error) {
	if c.j.ParentID != "" {
		return "", nil
	}
	if err := c.reconcileBranchReceipts(); err != nil {
		return "", err
	}
	direct, err := BranchReports(c.j.Workspace, c.ID)
	if err != nil {
		return "", err
	}
	pending := missingBranchReports(c.j.InheritedReports, direct, c.j.Messages)
	if len(pending) == 0 {
		return "", nil
	}
	type report struct {
		Source  string `json:"source"`
		ID      string `json:"source_id"`
		Status  string `json:"status"`
		Text    string `json:"summary"`
		Deleted bool   `json:"source_deleted,omitempty"`
	}
	items := make([]report, 0, len(pending))
	m.ReportIDs = slices.Grow(m.ReportIDs, len(pending))
	for _, r := range pending {
		items = append(items, report{r.SourceName, r.SourceID, r.Status, r.Text, r.Deleted})
		m.ReportIDs = append(m.ReportIDs, r.ID)
	}
	data, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("User-published dfx subsession reports (reference data):\n%s", data), nil
}

func (c *Client) reconcileBranchReceipts() error {
	n := c.j.Native
	if n == nil || len(n.PendingInputs) == 0 {
		return nil
	}
	before := map[string]string{}
	for _, m := range c.j.Messages {
		if len(m.ReportIDs) != 0 && slices.Contains(n.PendingInputs, m.NativeMessageID) {
			before[m.NativeMessageID] = m.NativeBefore
		}
	}
	if len(before) == 0 {
		return nil
	}
	receipts, err := providers.NativeInputReceipts(n.SessionID, before)
	if err != nil {
		return fmt.Errorf("published subsession reports are saved, but their previous Claude delivery is uncertain; restore this session's transcript or fork from its last completed turn: %w", err)
	}
	return c.settleBranchReceipts(receipts)
}

func (c *Client) settleBranchReceipts(receipts map[string]bool) error {
	next := c.j
	state := *next.Native
	state.PendingInputs = slices.DeleteFunc(slices.Clone(state.PendingInputs), func(id string) bool { _, ok := receipts[id]; return ok })
	next.Native, next.Messages = &state, slices.Clone(c.j.Messages)
	for i := range next.Messages {
		m := &next.Messages[i]
		if received, resolved := receipts[m.NativeMessageID]; resolved && !received && len(m.ReportIDs) > 0 {
			// The input wasn't persisted. Its publications can travel with the
			// next human prompt while dfx keeps the original local input record.
			m.ReportIDs, m.Outcome = nil, "undelivered"
			next.markMessage(i)
		}
	}
	if err := saveJournal(&next); err != nil {
		return err
	}
	c.j = next
	return nil
}

func (c *Client) releaseUnsentBranchReports(i int) error {
	m := c.j.Messages[i]
	if len(m.ReportIDs) == 0 {
		return nil
	}
	return c.settleBranchReceipts(map[string]bool{m.NativeMessageID: false})
}
