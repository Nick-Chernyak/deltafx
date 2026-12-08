// Package document loads local Markdown for the terminal's read-only preview.
package document

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxBytes = 1 << 20

// LinkPath accepts a local drive path or a path relative to the chat's
// directory. Windows devices, alternate streams and network URLs aren't files
// the reader should open when someone clicks a link in an assistant reply.
func LinkPath(path string) bool {
	if !strings.EqualFold(filepath.Ext(path), ".md") || strings.ContainsAny(path, "?<>|\"") || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return false
	}
	p := filepath.FromSlash(path)
	vol := filepath.VolumeName(p)
	if vol != "" && (len(vol) != 2 || vol[1] != ':' || !filepath.IsAbs(p)) {
		return false
	}
	tail := strings.TrimPrefix(p, vol)
	if vol == "" && strings.HasPrefix(tail, string(filepath.Separator)) || strings.Contains(tail, ":") {
		return false
	}
	tail = strings.TrimLeft(filepath.Clean(tail), string(filepath.Separator))
	for strings.HasPrefix(tail, ".."+string(filepath.Separator)) {
		tail = tail[3:]
	}
	return filepath.IsLocal(tail)
}

// ReadSelected follows the local Markdown path the user explicitly opened.
// The automatic preview tool uses Read, which stays rooted in its directory.
func ReadSelected(workspace, path string) (string, string, error) {
	if !LinkPath(path) || workspace == "" {
		return "", "", errors.New("choose a local Markdown (.md) file")
	}
	p := filepath.FromSlash(path)
	if !filepath.IsAbs(p) {
		p = filepath.Join(workspace, p)
	}
	p = filepath.Clean(p)
	if rel, err := filepath.Rel(workspace, p); err == nil && filepath.IsLocal(rel) {
		return Read(workspace, rel)
	}
	_, text, err := Read(filepath.Dir(p), filepath.Base(p))
	if err != nil {
		return "", "", err
	}
	return filepath.ToSlash(p), text, nil
}

// Read returns a workspace-relative display path and UTF-8 Markdown. OpenRoot
// enforces containment at open time, including intermediate directory links.
func Read(workspace, path string) (string, string, error) {
	if workspace == "" || path == "" || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return "", "", errors.New("expected a workspace Markdown path")
	}
	path = filepath.FromSlash(path)
	if filepath.IsAbs(path) {
		var err error
		path, err = filepath.Rel(workspace, path)
		if err != nil {
			return "", "", errors.New("document is outside the workspace")
		}
	}
	path = filepath.Clean(path)
	if !filepath.IsLocal(path) || strings.Contains(path, ":") || !strings.EqualFold(filepath.Ext(path), ".md") {
		return "", "", errors.New("preview requires a .md file inside the workspace")
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return "", "", err
	}
	defer root.Close()
	f, err := root.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", "", err
	}
	if !st.Mode().IsRegular() {
		return "", "", errors.New("preview requires a regular file")
	}
	if st.Size() > MaxBytes {
		return "", "", errors.New("document exceeds the 1 MiB preview limit")
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return "", "", err
	}
	if len(b) > MaxBytes {
		return "", "", errors.New("document exceeds the 1 MiB preview limit")
	}
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return "", "", errors.New("preview requires UTF-8 text")
	}
	return filepath.ToSlash(path), strings.TrimPrefix(string(b), "\uFEFF"), nil
}
