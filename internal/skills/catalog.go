// Package skills locates SKILL.md files in the roots used by FX's Windows build.
// The Go harness loads selected instructions and resolves additional resources here.
package skills

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"deltafx/internal/mods"
	"deltafx/internal/profile"
)

type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Path        string `json:"location"`
	Source      string `json:"source"`
	Managed     bool   `json:"-"`
}

type Catalog struct {
	Workspace, Home, Managed string
}

func ForWorkspace(workspace string) (Catalog, error) {
	home := os.Getenv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	profile, err := profile.Dir()
	if err != nil {
		return Catalog{}, err
	}
	return Catalog{Workspace: workspace, Home: home, Managed: filepath.Join(profile, "skills")}, nil
}

func validName(s string) bool {
	return s != "" && len(s) <= 256 && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0 && filepath.IsLocal(s) && s != "." && s != ".." && !strings.ContainsAny(s, "\\/:*?\"<>|") && !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, " ")
}

const headerLimit = 64 * 1024

// FX accepts a file without frontmatter under its directory's name. If a
// header is present its top-level name is required and malformed files are skipped.
func metadata(dir string) (Skill, error) {
	path := filepath.Join(dir, "SKILL.md")
	f, e := os.Open(path)
	if e != nil {
		return Skill{}, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return Skill{}, e
	}
	if !info.Mode().IsRegular() {
		return Skill{}, errors.New("SKILL.md is not a regular file")
	}
	data, e := io.ReadAll(io.LimitReader(f, headerLimit+1))
	if e != nil {
		return Skill{}, e
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	item := Skill{Name: filepath.Base(dir), Path: dir}
	if content == "---" || strings.HasPrefix(content, "---\n") {
		lines := strings.Split(content, "\n")
		item.Name = ""
		seen := map[string]bool{}
		closed := false
		for i := 1; i < len(lines); i++ {
			line := lines[i]
			if line == "---" {
				closed = true
				break
			}
			if line == "" || line[0] == ' ' || line[0] == '\t' {
				continue
			}
			key, v, ok := strings.Cut(line, ":")
			key = strings.TrimSpace(key)
			if !ok || (key != "name" && key != "description") {
				continue
			}
			if seen[key] {
				return Skill{}, errors.New("duplicate skill metadata")
			}
			seen[key] = true
			v = strings.TrimSpace(v)
			if v != "" && (v[0] == '\'' || v[0] == '"' || v[len(v)-1] == '\'' || v[len(v)-1] == '"') {
				if len(v) < 2 || v[0] != v[len(v)-1] {
					return Skill{}, errors.New("malformed quoted metadata")
				}
				v = v[1 : len(v)-1]
			}
			if key == "name" {
				item.Name = v
				continue
			}
			if v == ">" || v == ">-" || v == "|" {
				v = ""
			}
			for i+1 < len(lines) && strings.HasPrefix(lines[i+1], " ") {
				i++
				v += " " + strings.TrimSpace(lines[i])
			}
			item.Description = strings.TrimSpace(v)
		}
		if !closed {
			return Skill{}, errors.New("incomplete skill frontmatter")
		}
	}
	if !validName(item.Name) {
		return Skill{}, errors.New("invalid or missing skill name")
	}
	return item, nil
}

// List mirrors the root precedence in FX's src/builtins/skills.zig. Directory
// aliases collapse by canonical path. Distinct skills sharing a name remain visible.
func (c Catalog) List() ([]Skill, error) {
	type root struct {
		path, source string
		managed      bool
	}
	var roots []root
	for _, ref := range []string{".dfx/skills", ".fx/skills", "skills", ".opencode/skills", ".codex/skills", ".claude/skills", ".agents/skills", ".claw/skills"} {
		roots = append(roots, root{filepath.Join(c.Workspace, filepath.FromSlash(ref)), "workspace/" + ref, false})
	}
	roots = append(roots, root{c.Managed, "Δf profile", true})
	bundles, modErr := mods.Enabled()
	for _, bundle := range bundles {
		roots = append(roots, root{filepath.Join(bundle.Root, "skills"), "mod " + bundle.Name, false})
	}
	legacy := os.Getenv("FX_HOME")
	if legacy == "" {
		legacy = filepath.Join(c.Home, ".fx")
	}
	roots = append(roots, root{filepath.Join(legacy, "skills"), "FX profile (imported)", false})
	for _, ref := range []string{".config/opencode/skills", ".codex/skills", ".claude/skills", ".agents/skills", ".claw/skills"} {
		roots = append(roots, root{filepath.Join(c.Home, filepath.FromSlash(ref)), "~/" + ref, false})
	}
	seen := map[string]bool{}
	var list []Skill
	var errs []error
	if modErr != nil {
		errs = append(errs, modErr)
	}
	for _, root := range roots {
		entries, err := os.ReadDir(root.path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".") || (!entry.IsDir() && (root.managed || entry.Type()&os.ModeSymlink == 0)) {
				continue
			}
			path := filepath.Join(root.path, entry.Name())
			canonical, err := filepath.EvalSymlinks(path)
			if err != nil {
				continue
			}
			fold := strings.ToLower(canonical)
			if seen[fold] {
				continue
			}
			item, err := metadata(path)
			if err != nil {
				continue
			}
			seen[fold] = true
			item.Path = canonical
			item.Source = root.source
			item.Managed = root.managed
			list = append(list, item)
		}
	}
	slices.SortStableFunc(list, func(a, b Skill) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return list, errors.Join(errs...)
}

func (c Catalog) Create(name string) (string, error) {
	if !validName(name) || strings.HasPrefix(name, ".") {
		return "", errors.New("choose a single skill directory name")
	}
	if err := os.MkdirAll(c.Managed, 0700); err != nil {
		return "", err
	}
	dir := filepath.Join(c.Managed, name)
	if err := os.Mkdir(dir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "SKILL.md")
	body := fmt.Sprintf("---\nname: %s\ndescription: Describe when this skill should activate\n---\n\n# %s\n\nInstructions for this skill...\n", name, name)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		_ = os.Remove(dir)
		return "", err
	}
	return path, nil
}

func (c Catalog) Remove(name string) error {
	list, err := c.List()
	if err != nil {
		return err
	}
	var match []Skill
	for _, s := range list {
		if s.Managed && strings.EqualFold(s.Name, name) {
			match = append(match, s)
		}
	}
	if len(match) != 1 {
		return fmt.Errorf("expected one managed skill named %q; found %d", name, len(match))
	}
	root, err := filepath.EvalSymlinks(c.Managed)
	if err != nil {
		return err
	}
	path := match[0].Path
	if !strings.EqualFold(filepath.Dir(path), root) || !validName(filepath.Base(path)) {
		return errors.New("skill is outside the FX managed directory")
	}
	return os.RemoveAll(path)
}
