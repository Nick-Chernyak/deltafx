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
