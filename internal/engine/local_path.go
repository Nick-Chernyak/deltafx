package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Keep paths inside the starting directory portable in the journal. An
// external target carries its absolute path through review, execution and undo.
func localToolPath(workspace, path string) (string, bool, error) {
	path = filepath.FromSlash(path)
	head, tail, _ := strings.Cut(path, string(filepath.Separator))
	var base string
	var err error
	if head == "~" || strings.EqualFold(head, "$HOME") {
		base, err = os.UserHomeDir()
	} else {
		env := strings.ToUpper(head)
		switch {
		case strings.HasPrefix(env, "$ENV:"):
			env = env[len("$ENV:"):]
		case len(env) > 2 && env[0] == '%' && env[len(env)-1] == '%':
			env = env[1 : len(env)-1]
		default:
			env = ""
		}
		switch env {
		case "":
		case "HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP", "DFX_HOME":
			base = os.Getenv(env)
			if base == "" && env == "DFX_HOME" {
				base, err = ProfileDir()
			}
			if err == nil && !filepath.IsAbs(base) {
				return "", false, fmt.Errorf("%s is not set to an absolute directory", env)
			}
		default:
			return "", false, fmt.Errorf("unsupported directory variable %s; use its absolute path", env)
		}
	}
	if err != nil {
		return "", false, err
	}
	if base != "" {
		path = filepath.Join(base, tail)
	}
	return canonicalToolPath(workspace, path)
}

// Journal paths are literal. A directory originally named "~" or
// "%USERPROFILE%" in an old undo record must never acquire a new meaning.
func canonicalToolPath(workspace, path string) (string, bool, error) {
	if workspace == "" {
		return "", false, errors.New("missing working directory")
	}
	path = filepath.FromSlash(path)
	volume := filepath.VolumeName(path)
	unc := strings.HasPrefix(path, `\\`)
	if strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\\.\`) || strings.HasPrefix(path, `\??\`) ||
		(volume != "" && (!filepath.IsAbs(path) || !unc && (len(volume) != 2 || volume[1] != ':'))) ||
		(volume == "" && len(path) > 0 && os.IsPathSeparator(path[0])) || strings.Contains(path[len(volume):], ":") {
		return "", false, errors.New("use a regular file or directory on a local Windows drive")
	}
	for _, part := range strings.Split(filepath.ToSlash(path[len(volume):]), "/") {
		if part != "" && part != "." && part != ".." && (!filepath.IsLocal(part) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ")) {
			return "", false, errors.New("ambiguous Windows path component")
		}
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(workspace, path)
	}
	path = filepath.Clean(path)
	rel, err := filepath.Rel(workspace, path)
	if err == nil && filepath.IsLocal(rel) {
		return rel, false, nil
	}
	if strings.HasPrefix(path, `\\`) {
		return "", false, errors.New("remote paths outside the working directory are unsupported")
	}
	if !filepath.IsAbs(path) {
		return "", false, errors.New("cannot resolve a local absolute path")
	}
	return path, true, nil
}

func (c *Client) ownsLocalFiles() bool { return c != nil && c.j.ParentID == "" && c.owner == nil }
