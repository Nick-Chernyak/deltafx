package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Use the index for tracked paths (even in ignored directories), and Git's
// own ignore rules for untracked paths, including global and worktree rules.
func walkSearchPaths(ctx context.Context, root *os.Root, base string, visit fs.WalkDirFunc) error {
	entry, err := root.Lstat(base)
	if err != nil {
		return err
	}
	if !entry.IsDir() {
		return visit(base, fs.FileInfoToDirEntry(entry), nil)
	}
	dir := filepath.Join(root.Name(), filepath.FromSlash(base))
	git := func(args ...string) *exec.Cmd {
		prefix := []string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-C", dir}
		return exec.CommandContext(ctx, "git", append(prefix, args...)...)
	}
	repo := ""
	for parent := dir; ; parent = filepath.Dir(parent) {
		if _, e := os.Lstat(filepath.Join(parent, ".git")); e == nil {
			repo = parent
			break
		}
		if filepath.Dir(parent) == parent {
			break
		}
	}
	if repo != "" {
		if _, e := exec.LookPath("git"); errors.Is(e, exec.ErrNotFound) {
			return searchWithoutGit(ctx, root, base, repo, visit)
		} else if e != nil {
			return e
		}
	}
	if repo != "" && git("check-ignore", "-q", "--no-index", "--", ".").Run() != nil {
		list, err := git("ls-files", "--cached", "--others", "--exclude-standard", "-z", "--", ".").Output()
		if err != nil {
			return err
		}
		names := strings.Split(strings.TrimSuffix(string(list), "\x00"), "\x00")
		return visitSearchFiles(ctx, root, base, names, visit)
	}
	rulesRoot := root.Name()
	if repo != "" {
		// An explicitly selected ignored directory opens as its own search root.
		rulesRoot = dir
	}
	rules, _, err := ancestorSearchRules(rulesRoot, dir, nil, false)
	if err != nil {
		return err
	}
	return walkSearchTree(ctx, root, base, rulesRoot, rules, true, false, visit)
}

func visitSearchFiles(ctx context.Context, root *os.Root, base string, names []string, visit fs.WalkDirFunc) error {
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "" || !fs.ValidPath(name) || !filepath.IsLocal(name) {
			continue
		}
		p := path.Join(base, name)
		info, err := root.Lstat(p)
		if errors.Is(err, os.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
			continue
		}
		var d fs.DirEntry
		if err == nil {
			d = fs.FileInfoToDirEntry(info)
		}
		if e := visit(p, d, err); errors.Is(e, fs.SkipAll) {
			return nil
		} else if e != nil {
			return e
		}
	}
	return nil
}

func walkSearchTree(ctx context.Context, root *os.Root, base, rulesRoot string, rules []ignoreRule, skipDefaults, foldCase bool, visit fs.WalkDirFunc) error {
	return fs.WalkDir(root.FS(), base, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return visit(p, d, err)
		}
		rel, err := filepath.Rel(rulesRoot, filepath.Join(root.Name(), p))
		if err != nil {
			return err
		}
		rulePath := filepath.ToSlash(rel)
		if foldCase {
			rulePath = strings.ToLower(rulePath)
		}
		if p != base {
			if d.Name() == ".git" || foldCase && strings.EqualFold(d.Name(), ".git") {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			ignored := searchIgnored(rules, rulePath, d.IsDir())
			if d.IsDir() {
				switch d.Name() {
				case ".zig-cache", "zig-out", "node_modules", ".next", "dist", "build", "coverage":
					ignored = ignored || skipDefaults
				}
				if _, e := root.Lstat(path.Join(p, ".git")); e == nil || ignored {
					return fs.SkipDir
				}
			}
			if ignored {
				return nil
			}
		}
		if d.IsDir() {
			// Only ancestor rules apply. WalkDir visits each subtree together.
			rules = slices.DeleteFunc(rules, func(r ignoreRule) bool { return !withinSearchDir(rulePath, r.dir) })
			ignoreFile := path.Join(p, ".gitignore")
			if st, e := root.Lstat(ignoreFile); e == nil && st.Mode().IsRegular() {
				data, e := root.ReadFile(ignoreFile)
				if e != nil {
					return e
				}
				rules = appendSearchRules(rules, rulePath, data, foldCase)
			}
			return nil
		}
		return visit(p, d, nil)
	})
}

func searchIgnored(rules []ignoreRule, p string, isDir bool) bool {
	ignored := false
	for _, r := range rules {
		if r.matches(p, isDir) {
			ignored = !r.negate
		}
	}
	return ignored
}

func appendSearchRules(rules []ignoreRule, dir string, data []byte, foldCase bool) []ignoreRule {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		text, _, _ := strings.Cut(string(line), "\x00")
		if foldCase {
			text = strings.ToLower(text)
		}
		if r, ok := parseIgnoreRule(dir, text); ok {
			rules = append(rules, r)
		}
	}
	return rules
}

func ancestorSearchRules(root, dir string, rules []ignoreRule, foldCase bool) ([]ignoreRule, bool, error) {
	rel, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, false, fmt.Errorf("search directory outside repository: %s", dir)
	}
	if rel == "." {
		return rules, false, nil
	}
	p := "."
	for name := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		file := filepath.Join(root, p, ".gitignore")
		info, err := os.Lstat(file)
		if err == nil && info.Mode().IsRegular() {
			data, err := os.ReadFile(file)
			if err != nil {
				return nil, false, err
			}
			ruleDir := p
			if foldCase {
				ruleDir = strings.ToLower(ruleDir)
			}
			rules = appendSearchRules(rules, ruleDir, data, foldCase)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, false, err
		}
		p = path.Join(p, name)
		candidate := p
		if foldCase {
			candidate = strings.ToLower(p)
		}
		if searchIgnored(rules, candidate, true) {
			return rules, true, nil
		}
	}
	return rules, false, nil
}

func withinSearchDir(p, dir string) bool {
	return dir == "." || p == dir || strings.HasPrefix(p, dir+"/")
}

type ignoreRule struct {
	dir                         string
	glob                        fileGlob
	negate, directory, anchored bool
}

func parseIgnoreRule(dir, line string) (ignoreRule, bool) {
	line = strings.TrimSuffix(line, "\r")
	for strings.HasSuffix(line, " ") {
		// An odd run of backslashes quotes the space itself.
		withoutSpace := strings.TrimSuffix(line, " ")
		if (len(withoutSpace)-len(strings.TrimRight(withoutSpace, "\\")))%2 != 0 {
			break
		}
		line = strings.TrimSuffix(line, " ")
	}
	if line == "" || line[0] == '#' {
		return ignoreRule{}, false
	}
	rule := ignoreRule{dir: dir}
	line, rule.negate = strings.CutPrefix(line, "!")
	line, rule.directory = strings.CutSuffix(line, "/")
	rule.anchored = strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")
	// Ignore patterns use slash as a separator on every OS. A backslash
	// quotes the next character, including a leading '#' or '!'.
	rule.glob = fileGlob(strings.Split(line, "/"))
	return rule, line != ""
}

func (r ignoreRule) matches(p string, dir bool) bool {
	if !withinSearchDir(p, r.dir) || r.directory && !dir {
		return false
	}
	rel := strings.TrimPrefix(p, r.dir+"/")
	if r.anchored && len(r.glob) == 1 && strings.Contains(rel, "/") {
		return false
	}
	return r.glob.matches(rel)
}
