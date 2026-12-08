package skills

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Use Claude's Skill loader for FX/profile/mod skills. Only the skills
// subtree goes in this plugin: source hooks, executable plugin manifests,
// MCP configurations and unrelated workspace files aren't plugin inputs.
func nativeNames(list []Skill) map[string]string {
	names := make(map[string]string, len(list))
	used := map[string]bool{}
	for _, s := range list {
		if s.Source == "workspace/.claude/skills" || s.Source == "~/.claude/skills" {
			names[s.Path] = s.Name
			continue
		}
		name := strings.ToLower(s.Name)
		if used[name] {
			h := sha256.Sum256([]byte(s.Path))
			name += "-" + hex.EncodeToString(h[:4])
		}
		used[name] = true
		names[s.Path] = "dfx:" + name
	}
	return names
}

func (c Catalog) NativePrompt(text string) string {
	if !strings.Contains(text, "$") && !strings.HasPrefix(strings.TrimSpace(text), "/") {
		return text
	}
	list, _ := c.List()
	names := nativeNames(list)
	var selected []string
	for _, ref := range mentioned(text, list) {
		var matches []string
		for _, s := range list {
			if strings.EqualFold(s.Name, ref.name) && (ref.path == "" || strings.EqualFold(filepath.Clean(ref.path), s.Path)) {
				matches = append(matches, names[s.Path])
			}
		}
		switch len(matches) {
		case 0:
		case 1:
			selected = append(selected, matches[0])
		default:
			text += "\nMultiple skills match $" + ref.name + ". Ask which one to use: " + strings.Join(matches, ", ")
		}
	}
	if len(selected) > 0 {
		text += "\n\nUse the selected Claude skills: " + strings.Join(selected, ", ")
	}
	return text
}

func (c Catalog) WriteNativePlugin(dir string) (string, error) {
	list, err := c.List()
	if err != nil && len(list) == 0 {
		return "", err
	}
	names := nativeNames(list)
	var include []Skill
	for _, s := range list {
		if strings.HasPrefix(names[s.Path], "dfx:") {
			include = append(include, s)
		}
	}
	if len(include) == 0 {
		return "", nil
	}
	tmp, err := os.CreateTemp(dir, ".skills-*.zip")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	digest := sha256.New()
	z := zip.NewWriter(io.MultiWriter(tmp, digest))
	manifest, err := z.Create(".claude-plugin/plugin.json")
	if err != nil {
		return "", err
	}
	if _, err = io.WriteString(manifest, `{"name":"dfx","version":"1.0.0","description":"Skills from the dfx workspace and installed mods."}`); err != nil {
		return "", err
	}
	for _, s := range include {
		src, err := os.OpenRoot(s.Path)
		if err != nil {
			return "", err
		}
		base := "skills/" + strings.TrimPrefix(names[s.Path], "dfx:")
		err = fs.WalkDir(src.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == ".git" {
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			f, err := src.Open(filepath.FromSlash(rel))
			if err != nil {
				return err
			}
			defer f.Close()
			w, err := z.Create(path.Join(base, rel))
			if err != nil {
				return err
			}
			_, err = io.Copy(w, f)
			return err
		})
		src.Close()
		if err != nil {
			return "", fmt.Errorf("prepare native skill %s: %w", s.Name, err)
		}
	}
	if err = z.Close(); err != nil {
		return "", err
	}
	if err = tmp.Close(); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, "skills-"+hex.EncodeToString(digest.Sum(nil)[:12])+".zip")
	if _, err = os.Stat(dest); err == nil {
		return dest, nil
	}
	return dest, os.Rename(tmp.Name(), dest)
}
