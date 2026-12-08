package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"deltafx/internal/conversation"
	"deltafx/internal/hooks"
	"golang.org/x/sys/windows"
)

func nativeFileTool(name string) bool { return name == "Write" || name == "Edit" }

type nativeFileGrant struct {
	call                     conversation.Call
	path, before, textBefore string
	existed, human           bool
}

func nativeTextDigest(data []byte) string {
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	return contentDigest(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")))
}

func (g nativeFileGrant) preimageMatches(response any) bool {
	result, ok := response.(map[string]any)
	if !ok {
		return true
	}
	original, found := result["originalFile"]
	if !found {
		return true
	}
	if original == nil {
		return !g.existed
	}
	text, ok := original.(string)
	return ok && g.existed && nativeTextDigest([]byte(text)) == g.textBefore
}

// Claude may ask even after the host's automatic admission. In that case
// obtain the human decision, reusing only an explicit approval of this call.
func (c *Client) reuseNativeFileGrant(p *nativeRuntime, call conversation.Call) (bool, error) {
	g, ok := p.fileGrants[call.ID]
	if !ok {
		return false, nil
	}
	if g.call.Name != call.Name || !sameNativeArguments(g.call.Arguments, call.Arguments) || c.workerAccess() == "read-only" {
		return false, errors.New("file permission request differs from the admitted native write")
	}
	if err := c.verifyNativeFileGrant(g); err != nil {
		return false, err
	}
	return g.human, nil
}

func (c *Client) verifyNativeFileGrant(g nativeFileGrant) error {
	current, exists, err := nativeFileSnapshot(c.j.Workspace, g.path)
	if err != nil {
		return err
	}
	if exists != g.existed || contentDigest(current) != g.before {
		return errors.New("file changed while awaiting Claude permission; request again")
	}
	return nil
}

// Resolve an existing prefix without creating parents. os.Root and the final
// no-follow file handle check the workspace path again during capture.
func nativeFilePath(workspace, path string) (rel, absolute string, err error) {
	lexical, outside, err := localToolPath(workspace, path)
	if err != nil {
		return "", "", err
	}
	path = lexical
	if !outside {
		path = filepath.Join(workspace, lexical)
	}
	anchor := filepath.VolumeName(path) + string(os.PathSeparator)
	suffix, err := filepath.Rel(anchor, path)
	if err != nil {
		return "", "", err
	}
	if !outside {
		anchor, suffix = workspace, lexical
	}
	if suffix == "." {
		return "", "", errors.New("expected a file below the workspace")
	}
	// Walk from a known root in order. Never follow a junction (including a
	// local-looking directory redirecting to a network share) just to classify
	// a proposed tool use. The model can target its real directory explicitly.
	prefix := anchor
	for _, part := range strings.Split(suffix, string(os.PathSeparator)) {
		prefix = filepath.Join(prefix, part)
		info, err := os.Lstat(prefix)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return "", "", err
		}
		attr, ok := info.Sys().(*syscall.Win32FileAttributeData)
		if !ok || attr.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return "", "", errors.New("native file writes through a symlink or junction require its real path")
		}
		if prefix == path && !info.Mode().IsRegular() {
			return "", "", errors.New("expected a regular file")
		}
	}
	if outside {
		return "", path, nil
	}
	return lexical, path, nil
}

// Claude owns its own Markdown memory and plan documents. Other local
// configuration and source files go through the same review and undo as DFX.
func claudePrivateDocument(workspace, path string) bool {
	if !strings.EqualFold(filepath.Ext(path), ".md") {
		return false
	}
	cfg := os.Getenv("CLAUDE_CONFIG_DIR")
	if cfg == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		cfg = filepath.Join(home, ".claude")
	}
	rel, err := filepath.Rel(cfg, path)
	if err == nil && filepath.IsLocal(rel) {
		parts := strings.Split(strings.ToLower(filepath.ToSlash(rel)), "/")
		if len(parts) == 2 && parts[0] == "plans" ||
			len(parts) >= 4 && parts[0] == "projects" && parts[2] == "memory" {
			return true
		}
	}
	// Only the user's own choice can opt a custom memory directory out of
	// DFX journaling. Repository settings cannot exempt arbitrary file edits.
	f, err := os.Open(filepath.Join(cfg, "settings.json"))
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return false
	}
	var settings struct {
		Memory string `json:"autoMemoryDirectory"`
	}
	if json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&settings) != nil {
		return false
	}
	raw := filepath.FromSlash(settings.Memory)
	if !filepath.IsAbs(raw) && !strings.HasPrefix(raw, "~"+string(filepath.Separator)) {
		return false
	}
	dir, outside, err := localToolPath(workspace, raw)
	if err != nil {
		return false
	}
	if !outside {
		dir = filepath.Join(workspace, dir)
	}
	return strings.EqualFold(filepath.Dir(path), dir)
}

func nativeMutationContent(name string, raw json.RawMessage, before []byte, existed bool) ([]byte, error) {
	var args struct {
		Content *string
		Old     *string `json:"old_string"`
		New     *string `json:"new_string"`
		All     bool    `json:"replace_all"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, err
	}
	bom := []byte{0xef, 0xbb, 0xbf}
	body := bytes.TrimPrefix(before, bom)
	crlf := bytes.Contains(body, []byte("\r\n"))
	lf := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
	var text string
	if name == "write_file" {
		if args.Content == nil {
			return nil, errors.New("missing write content")
		}
		text = *args.Content
	} else {
		if args.Old == nil || args.New == nil {
			return nil, errors.New("missing edit strings")
		}
		old, newText := lf(*args.Old), lf(*args.New)
		text = lf(string(body))
		if old == "" {
			if len(body) > 0 {
				return nil, errors.New("empty old_string requires a new or empty file")
			}
			text = newText
		} else {
			n := strings.Count(text, old)
			if n == 0 || n > 1 && !args.All {
				return nil, errors.New("expected a matching edit, unique unless replace_all is true")
			}
			if len(newText) > len(old) && int64(n)*int64(len(newText)-len(old))+int64(len(text)) > maxUndoFile {
				return nil, errors.New("tracked file changes support files up to 16 MiB")
			}
			text = strings.ReplaceAll(text, old, newText)
		}
	}
	if existed && crlf {
		text = strings.ReplaceAll(lf(text), "\n", "\r\n")
	}
	if bytes.HasPrefix(before, bom) && !strings.HasPrefix(text, string(bom)) {
		text = string(bom) + text
	}
	if len(text) > maxUndoFile {
		return nil, errors.New("tracked file changes support files up to 16 MiB")
	}
	return []byte(text), nil
}

func nativeFileSnapshot(workspace, rel string) ([]byte, bool, error) {
	dir, err := resolveParent(workspace, rel, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer dir.Close()
	name := filepath.Base(rel)
	f, err := openUndoFile(dir, name, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, protectAllowlist(dir, name, nil)
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	if err := protectAllowlist(dir, name, f); err != nil {
		return nil, false, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return nil, false, err
	}
	if info.NumberOfLinks > 1 {
		return nil, false, errors.New("cannot track a native write to a file with multiple hard links")
	}
	data, err := getContent(f)
	return data, true, err
}

func (c *Client) nativeFileScope(ctx context.Context, p *nativeRuntime, call conversation.Call) error {
	scopes := newScopedBatch(&c.j)
	hold, err := scopes.visit(ctx, c, call)
	if err != nil {
		return err
	}
	if notes := scopes.resultNotes(); len(notes) > 0 {
		if p.fileScopes == nil {
			p.fileScopes = map[string][]conversation.ScopedRule{}
		}
		p.fileScopes[call.ID] = notes
		if hold {
			return errors.New(carriedScopeText(conversation.Message{Text: scopedCallDeferred, ScopedRules: notes}))
		}
	}
	return nil
}

// A hook inspects native arguments and prepares undo. Only Claude executes
// the mutation. Private Claude files outside the workspace use its own rules.
func (c *Client) nativeFilePre(ctx context.Context, p *nativeRuntime, fields, specific map[string]any, hint hooks.Decision) error {
	args, _ := fields["tool_input"].(map[string]any)
	if updated, ok := specific["updatedInput"].(map[string]any); ok {
		args = updated
	}
	name, _ := fields["tool_name"].(string)
	id, _ := fields["tool_use_id"].(string)
	path, _ := args["file_path"].(string)
	if !c.ownsLocalFiles() {
		_, outside, err := localToolPath(c.j.Workspace, path)
		if err != nil {
			return err
		}
		if outside {
			return errors.New("worker file edits must stay inside its workspace")
		}
	}
	rel, absolute, err := nativeFilePath(c.j.Workspace, path)
	if err != nil {
		return err
	}
	if c.workerAccess() == "read-only" {
		return errors.New("blocked by read-only mode")
	}
	if c.ownsLocalFiles() && claudePrivateDocument(c.j.Workspace, absolute) {
		return nil
	}
	if rel == "" {
		rel = absolute
	}
	if p.tools.plan {
		return errors.New("file edits are blocked in Claude plan mode")
	}
	if id == "" {
		return errors.New("missing Claude tool-use ID for tracked write")
	}
	if _, exists := p.fileGrants[id]; exists || nativeToolResultExists(c.j.Messages, id) {
		return errors.New("this Claude tool-use ID was already handled")
	}
	mapped := "write_file"
	if name == "Edit" {
		mapped = "edit_file"
	}
	if !c.allowsWorkerTool(mapped) {
		return errors.New("file tool unavailable in this worker profile")
	}
	for _, r := range c.j.Changes {
		if r.Phase == "native" && strings.EqualFold(r.Path, rel) {
			return errors.New("another native write to this file is awaiting its result")
		}
	}
	copyArgs := make(map[string]any, len(args))
	for key, value := range args {
		if key != "file_path" {
			copyArgs[key] = value
		}
	}
	copyArgs["path"] = rel
	raw, err := json.Marshal(copyArgs)
	if err != nil {
		return err
	}
	call := conversation.Call{ID: id, Name: mapped, Arguments: raw}
	if err := c.nativeFileScope(ctx, p, call); err != nil {
		return err
	}
	before, existed, err := nativeFileSnapshot(c.j.Workspace, rel)
	if err != nil {
		return err
	}
	after, err := nativeMutationContent(mapped, raw, before, existed)
	if err != nil {
		return err
	}
	admission := callAdmission{nativeFile: true}
	if err := c.approveTool(ctx, call, hint, filepath.IsAbs(rel), &admission); err != nil {
		return err
	}
	if !c.allowsWorkerTool(mapped) || c.workerAccess() == "read-only" || admissionModeChanged(admission.mode, c.workerAccess()) {
		return errors.New("permission changed during file admission; request again")
	}
	if err := c.nativeFileScope(ctx, p, call); err != nil {
		return err
	}
	newRel, newAbsolute, err := nativeFilePath(c.j.Workspace, path)
	if err != nil {
		return err
	}
	if newRel == "" {
		newRel = newAbsolute
	}
	if !strings.EqualFold(newRel, rel) || !strings.EqualFold(newAbsolute, absolute) {
		return errors.New("target changed during file admission")
	}
	current, exists, err := nativeFileSnapshot(c.j.Workspace, rel)
	if err != nil {
		return err
	}
	if existed != exists || !bytes.Equal(before, current) {
		return errors.New("file changed during admission; request again")
	}
	if !existed || !bytes.Equal(before, after) {
		record := fileChange{ID: makeID(), Path: rel, Existed: existed, Before: before, After: contentDigest(after), Phase: "native", NativeCall: id}
		dir, err := sessionDir(c.ID)
		if err != nil {
			return err
		}
		record, err = storeChange(dir, record)
		if err != nil {
			return err
		}
		if err = c.saveChanges(append(slices.Clone(c.j.Changes), record)); err != nil {
			return err
		}
	}
	if !strings.EqualFold(path, absolute) {
		cloned := make(map[string]any, len(args))
		for k, v := range args {
			cloned[k] = v
		}
		cloned["file_path"] = absolute
		args = cloned
		specific["updatedInput"] = cloned
	}
	raw, err = json.Marshal(args)
	if err != nil {
		return err
	}
	if p.fileGrants == nil {
		p.fileGrants = map[string]nativeFileGrant{}
	}
	p.fileGrants[id] = nativeFileGrant{call: conversation.Call{ID: id, Name: name, Arguments: raw}, path: rel, before: contentDigest(before), textBefore: nativeTextDigest(before), existed: existed, human: admission.didAskHuman}
	delete(specific, "permissionDecision") // DFX has already asked when required.
	return nil
}

// Commit only if the predicted bytes are present. A failed operation or a
// concurrent editor must never give /undo ownership of a different write.
func (c *Client) finishNativeFile(id string, failed bool) error {
	for i, r := range c.j.Changes {
		if r.Phase != "native" || r.NativeCall != id {
			continue
		}
		if err := validateChange(r); err != nil {
			return err
		}
		if filepath.IsAbs(r.Path) && !c.ownsLocalFiles() {
			return errors.New("worker cannot recover an external native file change")
		}
		data, exists, err := nativeFileSnapshot(c.j.Workspace, r.Path)
		if err != nil {
			return err
		}
		records := slices.Clone(c.j.Changes)
		hash := ""
		if exists {
			hash = contentDigest(data)
		}
		if !failed && hash == r.After {
			records[i].Phase, records[i].NativeCall = "", ""
		} else {
			if hash != r.beforeDigest() {
				c.emit(Event{Kind: "notice", Text: fmt.Sprintf("DFX could not verify Claude's change to %s for undo. The current contents were preserved.", r.Path)})
			}
			records = slices.Delete(records, i, i+1)
		}
		if !slices.ContainsFunc(records, func(r fileChange) bool { return r.Phase == "native" }) {
			records = trimChanges(records)
		}
		return c.saveChanges(records)
	}
	return nil
}

func (c *Client) settleNativeFiles() error {
	for _, r := range c.j.Changes {
		if r.Phase == "native" {
			if c.native != nil {
				if _, active := c.native.fileGrants[r.NativeCall]; active {
					continue
				}
			}
			if err := c.finishNativeFile(r.NativeCall, false); err != nil {
				return err
			}
		}
	}
	return nil
}
