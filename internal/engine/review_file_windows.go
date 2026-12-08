package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/windows"

	"deltafx/internal/conversation"
	"deltafx/internal/riskreview"
)

// Keep the fast workspace grant bound to the path Windows actually opens.
// os.Root confines traversal; this also distinguishes in-workspace junctions
// pointing at a sensitive path. Sensitive changes bind the reviewed preimage.
type autoFile struct {
	path              string
	sensitive, exists bool
	digest            string
	size              int64
	removed           string
}
type fileGrantKey struct{}

func handlePath(f *os.File) (string, error) {
	var buf [512]uint16
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), 0)
	if err != nil {
		return "", err
	}
	if n < uint32(len(buf)) {
		return windows.UTF16ToString(buf[:n]), nil
	}
	if n > 32768 {
		return "", errors.New("file path is too long")
	}
	long := make([]uint16, n+1)
	n, err = windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &long[0], uint32(len(long)), 0)
	if err != nil {
		return "", err
	}
	if n >= uint32(len(long)) {
		return "", errors.New("unstable file path")
	}
	return windows.UTF16ToString(long[:n]), nil
}
func volumePath(p string) string {
	if strings.HasPrefix(p, `\\?\UNC\`) {
		return `\\` + p[len(`\\?\UNC\`):]
	}
	return strings.TrimPrefix(p, `\\?\`)
}
func sensitiveFile(path string) bool {
	path = strings.ToLower(filepath.ToSlash(volumePath(path)))
	if profile, err := ProfileDir(); err == nil {
		if canonical, err := filepath.EvalSymlinks(profile); err == nil {
			profile = canonical
		}
		base := strings.ToLower(filepath.ToSlash(volumePath(filepath.Clean(profile))))
		if path == base || strings.HasPrefix(path, base+"/") {
			return true
		}
	}
	// The standard Codex worktree directory contains ordinary project checkouts.
	if home, err := os.UserHomeDir(); err == nil {
		base := strings.ToLower(filepath.ToSlash(filepath.Join(home, ".codex", "worktrees"))) + "/"
		if strings.HasPrefix(path, base) {
			path = path[len(base):]
		}
	}
	// Configuration of the harness, other local agents and authentication
	// programs can change what future sessions execute or disclose.
	for _, part := range strings.Split(path, "/") {
		switch part {
		case ".git", ".ssh", ".gnupg", ".codex", ".claude", ".agents", ".fx", ".dfx", ".vscode", ".github", ".husky", "authorized_keys", ".zshrc", ".bashrc", ".bash_profile", ".profile", ".gitconfig", ".gitmodules", ".gitattributes", "agents.md", "claude.md":
			return true
		}
		if secretTargetPart(part) || part == "profile.ps1" || strings.HasSuffix(part, "_profile.ps1") {
			return true
		}
	}
	for _, part := range []string{"/start menu/programs/startup/", "/library/launchagents/", "/library/launchdaemons/", "/.config/autostart/", "/.config/fish/config.fish", "/system32/tasks/"} {
		if strings.Contains("/"+path, part) {
			return true
		}
	}
	return false
}
func inspectAutoFile(workspace string, call conversation.Call, native bool) (*autoFile, error) {
	var args struct{ Path string }
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return nil, err
	}
	p := filepath.Clean(args.Path)
	if !filepath.IsLocal(p) || strings.Contains(p, ":") || p == "." {
		return nil, errors.New("use a workspace-relative file path")
	}
	// Windows treats trailing periods/spaces and stream suffixes specially.
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return nil, errors.New("ambiguous Windows file name")
		}
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	parent := filepath.Dir(p)
	suffix := filepath.Base(p)
	var dir *os.File
	for {
		dir, err = root.Open(parent)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) || parent == "." {
			return nil, err
		}
		suffix = filepath.Join(filepath.Base(parent), suffix)
		parent = filepath.Dir(parent)
	}
	defer dir.Close()
	base, err := handlePath(dir)
	if err != nil {
		return nil, err
	}
	proof := &autoFile{path: filepath.Join(base, suffix)}
	if parent == filepath.Dir(p) {
		existing, err := openUndoFile(dir, suffix, false)
		if err == nil {
			defer existing.Close()
			proof.exists = true
			proof.path, err = handlePath(existing)
			if err != nil {
				return nil, err
			}
			proof.sensitive = sensitiveFile(proof.path)
			if proof.sensitive {
				info, err := existing.Stat()
				if err != nil {
					return nil, err
				}
				proof.size = info.Size()
				if proof.size > maxUndoFile {
					return nil, errors.New("file exceeds the tracked edit size limit")
				}
				before, err := getContent(existing)
				if err != nil {
					return nil, err
				}
				proof.digest = contentDigest(before)
				proof.removed, err = reviewFileChange(proof.path, call, before, true, native)
				if err != nil {
					return nil, err
				}
			}
			return proof, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	proof.sensitive = sensitiveFile(proof.path)
	if proof.sensitive {
		if _, err = reviewFileChange(proof.path, call, nil, false, native); err != nil {
			return nil, err
		}
	}
	return proof, nil
}
func secretTargetPart(part string) bool {
	switch part {
	case ".ssh", ".gnupg", ".aws", ".azure", ".netrc", "_netrc", "credentials", "credentials.json", "auth.json", "tokens.json", "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa":
		return true
	}
	return part == ".env" || strings.HasPrefix(part, ".env.") || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") || strings.HasSuffix(part, ".pfx")
}

var secretMaterial = regexp.MustCompile("(?i)(-----BEGIN [^-]*(?:PRIVATE KEY|CREDENTIAL)|(?:api[_-]?key|access[_-]?token|refresh[_-]?token|password|client[_-]?secret|authorization)[\\x22'\\s]*[:=]|(?:gh[pousr]_|github_pat_|sk-(?:proj-|ant-)?)[a-zA-Z0-9_-]{16,})")

// Keep the exact proposal (in the call) and the removed lines (from this
// open handle) together. Omit unchanged context instead of exposing an
// entire config file. Missing or potentially secret evidence holds locally.
func reviewFileChange(path string, call conversation.Call, before []byte, existed, native bool) (string, error) {
	for _, part := range strings.Split(strings.ToLower(filepath.ToSlash(path)), "/") {
		if secretTargetPart(part) {
			return "", fmt.Errorf("%w: credential file requires an explicit user decision in ask mode", riskreview.ErrIncomplete)
		}
	}
	mutation := mutationContent
	if native {
		mutation = nativeMutationContent
	}
	after, err := mutation(call.Name, call.Arguments, before, existed)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(before) || !utf8.Valid(after) || bytes.IndexByte(before, 0) >= 0 || bytes.IndexByte(after, 0) >= 0 {
		return "", fmt.Errorf("%w: cannot describe a binary change", riskreview.ErrIncomplete)
	}
	if secretMaterial.Match(call.Arguments) || (call.Name == "write_file" && secretMaterial.Match(after)) {
		return "", fmt.Errorf("%w: cannot safely include the proposed content in review", riskreview.ErrIncomplete)
	}
	if bytes.Equal(before, after) {
		return "No lines changed.", nil
	}
	// Walk lines as slices rather than allocating a header for each line of
	// a large file. The proposed edit can contain millions of empty lines.
	removed, added := before, after
	first := 1
	for len(removed) > 0 && len(added) > 0 {
		old, next := firstLine(removed), firstLine(added)
		if !bytes.Equal(old, next) {
			break
		}
		removed, added = removed[len(old):], added[len(next):]
		first++
	}
	for len(removed) > 0 && len(added) > 0 {
		old, next := lastLine(removed), lastLine(added)
		if !bytes.Equal(old, next) {
			break
		}
		removed, added = removed[:len(removed)-len(old)], added[:len(added)-len(next)]
	}
	if len(removed) > 32<<10 || secretMaterial.Match(removed) || secretMaterial.Match(added) {
		return "", fmt.Errorf("%w: cannot safely include the changed lines in review", riskreview.ErrIncomplete)
	}
	return fmt.Sprintf("Removed lines starting at %d (exact text follows):\n%s", first, removed), nil
}
func firstLine(b []byte) []byte {
	if at := bytes.IndexByte(b, '\n'); at >= 0 {
		return b[:at+1]
	}
	return b
}
func lastLine(b []byte) []byte {
	end := len(b)
	if b[end-1] == '\n' {
		end--
	}
	return b[bytes.LastIndexByte(b[:end], '\n')+1:]
}
func (g *autoFile) evidence() string {
	return fmt.Sprintf("Canonical Windows target %s; existing file: %t; previous bytes: %d; preimage SHA-256: %s\n%s", volumePath(g.path), g.exists, g.size, g.digest, g.removed)
}
func checkAutoFile(ctx context.Context, dir *os.File, base string, current *os.File, before []byte) error {
	g, _ := ctx.Value(fileGrantKey{}).(*autoFile)
	if g == nil {
		return nil
	}
	var path string
	var err error
	if current != nil {
		path, err = handlePath(current)
	} else {
		path, err = handlePath(dir)
		path = filepath.Join(path, base)
	}
	if err != nil {
		return err
	}
	if !strings.EqualFold(path, g.path) || g.sensitive != sensitiveFile(path) || (g.sensitive && (g.exists != (current != nil) || (g.exists && g.digest != contentDigest(before)))) {
		return errors.New("file changed after admission; request a fresh review")
	}
	return nil
}
