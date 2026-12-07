package skills

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func ParseInstall(input string) (source, filter string) {
	input = strings.TrimSpace(input)
	for _, prefix := range []string{"npx skills add ", "bunx skills add "} {
		input = strings.TrimPrefix(input, prefix)
	}
	for _, marker := range []string{" --skill=", " --skill "} {
		if src, f, ok := strings.Cut(input, marker); ok {
			input = src
			filter = strings.TrimSpace(f)
			break
		}
	}
	// These are skills CLI switches people commonly paste with a repository URL.
	for {
		orig, priorFilter := input, filter
		for _, s := range []string{" -g", " -y", " --yes"} {
			input = strings.TrimSuffix(input, s)
			filter = strings.TrimSuffix(filter, s)
		}
		if orig == input && priorFilter == filter {
			break
		}
	}
	return strings.Trim(strings.TrimSpace(input), "\""), strings.Trim(filter, "\"")
}

func repoSource(source, filter string) (string, string, error) {
	if u, e := url.Parse(source); e == nil && u.Hostname() == "skills.sh" {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) != 3 {
			return "", "", errors.New("use a skills.sh/owner/repo/skill URL")
		}
		source = strings.Join(parts[:2], "/")
		if filter == "" {
			filter = parts[2]
		} else if filter != parts[2] {
			return "", "", errors.New("conflicting skill filters")
		}
	}
	if strings.HasPrefix(source, "https://") || strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "git@") {
		return source, filter, nil
	}
	repo, inline, ok := strings.Cut(source, "@")
	if ok {
		if filter != "" && filter != inline {
			return "", "", errors.New("conflicting skill filters")
		}
		filter = inline
		source = repo
	}
	parts := strings.Split(source, "/")
	if len(parts) != 2 || !validName(parts[0]) || !validName(parts[1]) || strings.ContainsAny(source, " \t#?") {
		return "", "", errors.New("choose a local directory, owner/repo, or a Git repository URL")
	}
	return "https://github.com/" + source + ".git", filter, nil
}

func (c Catalog) Install(ctx context.Context, source, filter string) ([]string, error) {
	if source == "" {
		return nil, errors.New("provide a skill folder or repository")
	}
	dir := source
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(c.Workspace, dir)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		url, selected, err := repoSource(source, filter)
		if err != nil {
			return nil, err
		}
		filter = selected
		tmp, err := os.MkdirTemp("", "dfx-skills-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		// Preserve the repository name for a root SKILL.md without frontmatter.
		name := strings.TrimSuffix(filepath.Base(url), ".git")
		if !validName(name) {
			name = "collection"
		}
		dir = filepath.Join(tmp, name)
		cmd := exec.CommandContext(ctx, "git", "clone", "--depth", "1", "--", url, dir)
		cmd.Dir = tmp
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("could not clone skill repository: %w", err)
		}
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	var plan []Skill
	destinations := map[string]bool{}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		if path != dir && d.IsDir() && (d.Name() == ".git" || strings.HasPrefix(d.Name(), ".nook-")) {
			return fs.SkipDir
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 || d.Name() != "SKILL.md" {
			return nil
		}
		folder := filepath.Dir(path)
		base := filepath.Base(folder)
		if !validName(base) || strings.HasPrefix(base, ".") {
			return nil
		}
		if within(folder, c.Managed) {
			return errors.New("the skill source contains its install directory")
		}
		item, e := metadata(folder)
		if e != nil {
			return nil
		}
		if filter != "" && item.Name != filter && base != filter {
			return nil
		}
		key := strings.ToLower(base)
		if destinations[key] {
			return fmt.Errorf("two source folders would both install as %s", base)
		}
		destinations[key] = true
		plan = append(plan, item)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(plan) == 0 {
		return nil, errors.New("no matching SKILL.md in the source")
	}
	if err = os.MkdirAll(c.Managed, 0700); err != nil {
		return nil, err
	}
	var installed []string
	for _, s := range plan {
		if err := c.installOne(ctx, s.Path); err != nil {
			return installed, err
		}
		installed = append(installed, s.Name)
	}
	return installed, nil
}

func within(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

func (c Catalog) installOne(ctx context.Context, src string) error {
	tmp, err := os.MkdirTemp(c.Managed, ".nook-install-")
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmp)
		}
	}()
	staged := filepath.Join(tmp, "new")
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if path != src && strings.HasPrefix(d.Name(), ".git") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		dest := filepath.Join(staged, rel)
		if d.IsDir() {
			return os.Mkdir(dest, 0700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		return errors.Join(err, out.Close())
	})
	if err != nil {
		return err
	}
	dest := filepath.Join(c.Managed, filepath.Base(src))
	backup := filepath.Join(tmp, "old")
	// Move complete directories on the same volume. A failed stage never changes
	// the installed skill, and a failed swap restores the previous directory.
	moved := false
	if err = os.Rename(dest, backup); err == nil {
		moved = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = os.Rename(staged, dest); err != nil {
		if moved {
			if restore := os.Rename(backup, dest); restore != nil {
				cleanup = false
				return fmt.Errorf("%w; previous version retained at %s", err, backup)
			}
		}
		return err
	}
	return nil
}
