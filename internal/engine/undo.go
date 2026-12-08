package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"deltafx/internal/conversation"
)

const (
	maxUndoEntries = 100
	maxUndoFile    = 16 << 20
	maxUndoHistory = 32 << 20
)

type fileChange struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	Existed    bool   `json:"existed,omitempty"`
	Before     []byte `json:"before,omitempty"` // inline in legacy v1 journals
	BeforeBlob string `json:"beforeBlob,omitempty"`
	BeforeSize int    `json:"beforeSize,omitempty"`
	After      string `json:"after"`
	Phase      string `json:"phase,omitempty"`      // writing or undoing while a filesystem change is in flight
	NativeCall string `json:"nativeCall,omitempty"` // native tool-use ID while Claude owns an in-flight write
}

type UndoPreview struct {
	ID, Path string
	Created  bool
}

func contentDigest(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
func fileDigest(f *os.File) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func (r fileChange) beforeDigest() string {
	if !r.Existed {
		return ""
	}
	if r.BeforeBlob != "" {
		return r.BeforeBlob
	}
	return contentDigest(r.Before)
}

func (c *Client) executeCall(ctx context.Context, call conversation.Call, known map[string]bool, queue *SteeringQueue) (string, error) {
	if !c.allowsWorkerTool(call.Name) || (c.j.ParentID != "" && c.workerAccess() == "read-only" && needsReview(call.Name)) {
		return "", errors.New("tool unavailable under this worker’s permissions")
	}
	if !known[call.Name] {
		return "", errors.New("unknown tool")
	}
	switch call.Name {
	case "monitor":
		return c.runMonitor(ctx, call)
	case "web_search":
		return c.webSearch(ctx, call.Arguments)
	case "web_fetch":
		return c.fetch(ctx, call.Arguments)
	case "show_document":
		return c.showDocument(call)
	case "ask_user_question":
		return c.askQuestions(ctx, call)
	case "subagent":
		return c.runSubagent(ctx, call, queue)
	case "shell", "run_command":
		return c.runShell(ctx, call.Arguments, queue)
	case "write_file", "edit_file":
		return applyWrite(ctx, c.j.Workspace, call, c)
	default:
		return execute(ctx, c.j.Workspace, call, known)
	}
}

// All subsequent opens, renames and removals use this same directory handle.
func resolveParent(workspace, path string, create bool) (*os.File, error) {
	p, _, err := canonicalToolPath(workspace, path)
	if err != nil {
		return nil, err
	}
	if p == filepath.Dir(p) {
		return nil, errors.New("expected a file path")
	}
	return openChangeDir(workspace, filepath.Dir(p), create)
}

func openChangeDir(workspace, parent string, create bool) (*os.File, error) {
	if filepath.IsAbs(parent) {
		return absoluteChangeDir(parent, create)
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if create {
		if err := root.MkdirAll(parent, 0755); err != nil {
			return nil, err
		}
	}
	return root.Open(parent)
}

func getContent(f *os.File) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(f, maxUndoFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxUndoFile {
		return nil, errors.New("tracked file changes support files up to 16 MiB")
	}
	return b, nil
}

// Both the tool preview and the actual replacement use the same bytes,
// including original line endings and an empty file's existence.
func mutationContent(name string, args json.RawMessage, before []byte, existed bool) ([]byte, error) {
	var a struct {
		Content, Text *string
		Old, New      *string
		OldString     *string `json:"old_string"`
		NewString     *string `json:"new_string"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, err
	}
	if name == "write_file" {
		if a.Content == nil {
			a.Content = a.Text
		}
		if a.Content == nil {
			return nil, errors.New("missing content")
		}
		return []byte(*a.Content), nil
	}
	if a.OldString == nil {
		a.OldString = a.Old
	}
	if a.NewString == nil {
		a.NewString = a.New
	}
	if !existed {
		return nil, os.ErrNotExist
	}
	if a.OldString == nil || *a.OldString == "" || a.NewString == nil {
		return nil, errors.New("provide a nonempty old fragment and a replacement")
	}
	old := []byte(*a.OldString)
	if len(before) > 4<<20 || !utf8.Valid(before) || bytes.Count(before, old) != 1 {
		return nil, errors.New("expected one unique match in a UTF-8 file up to 4 MiB")
	}
	return bytes.Replace(before, old, []byte(*a.NewString), 1), nil
}

func (c *Client) saveChanges(records []fileChange) error {
	j := c.j
	if j.Native != nil && len(j.Changes) == len(records)+1 {
		last := j.Changes[len(records)]
		if last.Phase == "undoing" {
			action := "removed the file created by this chat"
			if last.Existed {
				action = "restored the previous contents"
			}
			// Commit the context note with the undo. It reaches the next real
			// turn, including after recovery, without waking an idle model.
			j.Messages = append(j.Messages, conversation.Message{Role: "user", Recovery: true, Name: nativeContext, Text: fmt.Sprintf("The user undid a dfx change to %q and %s.", last.Path, action), Outcome: "queued", NativeMessageID: nativeUUID()})
		}
	}
	j.Changes = records
	if err := saveJournal(&j); err != nil {
		return err
	}
	old := c.j.Changes
	c.j = j
	// A persisted pop or trim is the first point at which its before-image
	// can be reclaimed. A cleanup error cannot revert the committed stack.
	if err := reclaimUndoBlobs(&j, old); err != nil {
		c.emit(Event{Kind: "notice", Text: "Could not reclaim unused undo data: " + err.Error()})
	}
	return nil
}

func trimChanges(records []fileChange) []fileChange {
	size := 0
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].BeforeBlob == "" {
			size += len(records[i].Before)
		} else {
			size += records[i].BeforeSize
		}
		if size > maxUndoHistory || len(records)-i > maxUndoEntries {
			return records[i+1:]
		}
	}
	return records
}

func applyWrite(ctx context.Context, workspace string, call conversation.Call, c *Client) (string, error) {
	if c != nil {
		if err := c.settleChange(); err != nil {
			return "", err
		}
	}
	var a struct{ Path string }
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
		return "", err
	}
	if a.Path == "" {
		return "", errors.New("missing file path")
	}
	p, outside, err := canonicalToolPath(workspace, a.Path)
	if err != nil {
		return "", err
	}
	if outside && !c.ownsLocalFiles() {
		return "", errors.New("external file writes require a parent chat")
	}
	dir, err := resolveParent(workspace, p, call.Name == "write_file")
	if err != nil {
		return "", err
	}
	defer dir.Close()
	base := filepath.Base(p)
	current, err := openUndoFile(dir, base, false)
	if err == nil {
		defer current.Close()
	}
	if err := protectAllowlist(dir, base, current); err != nil {
		return "", err
	}
	existed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var previous []byte
	if existed {

		previous, err = getContent(current)
		if err != nil {
			return "", err
		}
	}
	if err := checkAutoFile(ctx, dir, base, current, previous); err != nil {
		return "", err
	}
	content, err := mutationContent(call.Name, call.Arguments, previous, existed)
	if err != nil {
		return "", err
	}
	if len(content) > maxUndoFile {
		return "", errors.New("tracked file changes support files up to 16 MiB")
	}
	if existed && bytes.Equal(previous, content) {
		return fmt.Sprintf("%s already has the requested content", p), nil
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	r := fileChange{ID: makeID(), Path: p, Before: previous, Existed: existed, After: contentDigest(content), Phase: "writing"}
	// Write intent to the locked per-chat journal before publishing any change.
	var records []fileChange
	if c != nil {
		dir, err := sessionDir(c.ID)
		if err != nil {
			return "", err
		}
		r, err = storeChange(dir, r)
		if err != nil {
			return "", err
		}
		records = append(append([]fileChange(nil), c.j.Changes...), r)
		if err = c.saveChanges(records); err != nil {
			return "", err
		}
	}
	if err = replaceGuarded(ctx, dir, base, r.ID, current, content); err != nil {
		return "", err
	}
	if c != nil {
		r.Phase = ""
		records = append([]fileChange(nil), records...)
		records[len(records)-1] = r
		if err = c.saveChanges(trimChanges(records)); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("Saved %s (%d bytes)", p, len(content)), nil
}

// The original is locked while it is inspected. Parking it under a recorded
// name lets us publish the flushed replacement without ever replacing a file
// created concurrently by another process. A stopped process can be recovered
// from its recorded intent and the parked file on the next access.
func replaceGuarded(ctx context.Context, dir *os.File, base, id string, current *os.File, content []byte) error {
	stage, err := openUndoFile(dir, ".dfx-"+id+"-stage", true)
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			_ = deleteUndoFile(stage)
		}
		stage.Close()
	}()
	// If the process dies while writing, Windows removes the partial stage.
	if err = setUndoDisposition(stage, true); err != nil {
		return err
	}
	if _, err = stage.Write(content); err != nil {
		return err
	}
	if err = stage.Sync(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = setUndoDisposition(stage, false); err != nil {
		return err
	}
	if current != nil {
		if err = renameUndoFile(current, dir, ".dfx-"+id+"-hold"); err != nil {
			return err
		}
	}
	if err = renameUndoFile(stage, dir, base); err != nil {
		if current != nil {
			if back := renameUndoFile(current, dir, base); back != nil {
				return fmt.Errorf("publish %s: %w (original preserved as .dfx-%s-hold)", base, err, id)
			}
		}
		return err
	}
	published = true
	if current != nil {
		return deleteUndoFile(current)
	}
	return nil
}

func validateChange(r fileChange) error {
	id, err := hex.DecodeString(r.ID)
	if err != nil || len(id) != 12 {
		return errors.New("invalid file-change ID")
	}
	hash, err := hex.DecodeString(r.After)
	if err != nil || len(hash) != sha256.Size || len(r.Before) > maxUndoFile {
		return errors.New("invalid file-change record")
	}
	if filepath.IsAbs(r.Path) {
		volume := filepath.VolumeName(r.Path)
		rel, _, err := canonicalToolPath(volume+string(filepath.Separator), r.Path)
		if err != nil || len(volume) != 2 || volume[1] != ':' || rel == "." || filepath.Clean(r.Path) != r.Path {
			return errors.New("invalid absolute tracked path")
		}
	} else if !filepath.IsLocal(r.Path) || strings.Contains(r.Path, ":") {
		return errors.New("invalid tracked path")
	}
	return nil
}

// A committed change uses no private files. For an interrupted exchange, a
// matching held copy can safely be put back if the live name is still vacant.
func (c *Client) settleChange() error {
	if err := c.settleNativeFiles(); err != nil {
		return err
	}
	records := c.j.Changes
	if len(records) == 0 {
		return nil
	}
	i := len(records) - 1
	r := records[i]
	if err := validateChange(r); err != nil {
		return err
	}
	if filepath.IsAbs(r.Path) && !c.ownsLocalFiles() {
		return errors.New("worker cannot recover an external file change")
	}
	if r.Phase == "" || r.Phase == "native" {
		return nil
	}
	if r.Phase != "writing" && r.Phase != "undoing" {
		return errors.New("unknown file-change state")
	}
	dir, err := resolveParent(c.j.Workspace, r.Path, false)
	if errors.Is(err, os.ErrNotExist) && !r.Existed {
		return c.saveChanges(records[:i])
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	base := filepath.Base(r.Path)
	live, err := openUndoFile(dir, base, false)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	digest := ""
	if live != nil {
		defer live.Close()
		digest, err = fileDigest(live)
		if err != nil {
			return err
		}
	}
	old, want := r.beforeDigest(), r.After
	if r.Phase == "undoing" {
		old, want = want, old
	}
	for _, piece := range []struct{ name, hash string }{{"hold", old}, {"stage", want}} {
		f, err := openUndoFile(dir, ".dfx-"+r.ID+"-"+piece.name, false)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		defer f.Close()
		h, err := fileDigest(f)
		if err != nil {
			return err
		}
		if h != piece.hash {
			// A stage has never been live workspace content. Keep an unexpected
			// partial stage under a fresh name and allow subsequent retries.
			if piece.name == "stage" {
				saved := ".dfx-recovered-" + makeID()
				if err := renameUndoFile(f, dir, saved); err != nil {
					return err
				}
				c.emit(Event{Kind: "notice", Text: "Preserved an interrupted staging file next to " + r.Path + " as " + saved})
				continue
			}
			return fmt.Errorf("unexpected recovery file .dfx-%s-%s; inspect it before continuing", r.ID, piece.name)
		}
		if piece.name == "hold" && live == nil {
			if err = renameUndoFile(f, dir, base); err != nil {
				return err
			}
			digest = h
		} else if err = deleteUndoFile(f); err != nil {
			return err
		}
	}
	if digest == r.beforeDigest() {
		return c.saveChanges(records[:i])
	}
	next := append([]fileChange(nil), records...)
	next[i].Phase = ""
	return c.saveChanges(trimChanges(next))
}

func (c *Client) PreviewUndo(ctx context.Context) (UndoPreview, error) {
	_, finish, err := c.beginOperation(ctx)
	if err != nil {
		return UndoPreview{}, err
	}
	defer finish()
	if err = c.settleChange(); err != nil {
		return UndoPreview{}, err
	}
	r := c.j.Changes
	if len(r) == 0 {
		return UndoPreview{}, nil
	}
	last := r[len(r)-1]
	return UndoPreview{ID: last.ID, Path: last.Path, Created: !last.Existed}, nil
}

func (c *Client) Undo(ctx context.Context, id string) (string, error) {
	ctx, finish, err := c.beginOperation(ctx)
	if err != nil {
		return "", err
	}
	defer finish()
	if err = c.settleChange(); err != nil {
		return "", err
	}
	records := c.j.Changes
	if c.j.ParentID != "" && c.workerAccess() == "read-only" {
		return "", errors.New("worker is read-only")
	}
	i := len(records) - 1
	if i < 0 {
		return "Nothing to undo.", nil
	}
	r := records[i]
	if id != r.ID {
		return "", errors.New("the latest file change has changed; open /undo again")
	}
	if filepath.IsAbs(r.Path) && !c.ownsLocalFiles() {
		return "", errors.New("worker cannot undo an external file change")
	}
	dir, err := resolveParent(c.j.Workspace, r.Path, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !r.Existed {
			if err = c.saveChanges(records[:i]); err != nil {
				return "", err
			}
			return r.Path + " is already removed.", nil
		}
		return "", err
	}
	defer dir.Close()
	base := filepath.Base(r.Path)
	live, err := openUndoFile(dir, base, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if !r.Existed {
				if err = c.saveChanges(records[:i]); err != nil {
					return "", err
				}
				return r.Path + " is already removed.", nil
			}
			return "", fmt.Errorf("%s was removed after this edit; undo stopped", r.Path)
		}
		return "", err
	}
	defer live.Close()
	digest, err := fileDigest(live)
	if err != nil {
		return "", err
	}
	if digest != r.After {
		return "", fmt.Errorf("%s has changed since this edit; undo stopped", r.Path)
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	previous := r.Before
	if r.BeforeBlob != "" {
		session, err := sessionDir(c.ID)
		if err != nil {
			return "", err
		}
		previous, err = readBlob(session, r.BeforeBlob, r.BeforeSize)
		if err != nil {
			return "", fmt.Errorf("load undo for %s: %w", r.Path, err)
		}
	}
	next := append([]fileChange(nil), records...)
	next[i].Phase = "undoing"
	if err = c.saveChanges(next); err != nil {
		return "", err
	}
	if r.Existed {
		err = replaceGuarded(ctx, dir, base, r.ID, live, previous)
	} else {
		err = deleteUndoFile(live)
	}
	if err != nil {
		return "", err
	}
	if err = live.Close(); err != nil {
		return "", err
	}
	if err = c.saveChanges(records[:i]); err != nil {
		return "", err
	}
	if r.Existed {
		return "Restored " + r.Path, nil
	}
	return "Removed " + r.Path + " (created by this chat).", nil
}
