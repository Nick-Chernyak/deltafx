// Package themes resolves the FX theme names exposed by /theme.
package themes

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"deltafx/internal/mods"
	"deltafx/internal/profile"
)

//go:embed builtin/*.json
var shipped embed.FS

type Choice struct {
	Name, Source string
	path         string
	builtin      bool
}

var validName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func catalog(user string, bundles []mods.Bundle) ([]Choice, error) {
	base := []Choice{{Name: "off", Source: "Terminal colors"}, {Name: "fx", Source: "Δf adaptive colors"}}
	byName := make(map[string]Choice)
	for _, n := range []string{"geist", "breadbin", "dotmatrix", "beige", "editorial"} {
		byName[n] = Choice{Name: n, Source: "Built into FX", builtin: true}
	}
	byMod := make(map[string][]Choice)
	scan := func(folder, source string, add func(Choice)) error {
		files, err := os.ReadDir(folder)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		count := 0
		for _, f := range files {
			n, ok := strings.CutSuffix(f.Name(), ".json")
			if !ok || !f.Type().IsRegular() || !validName.MatchString(n) || n == "." || n == ".." || n == "fx" || n == "off" {
				continue
			}
			if count == 500 {
				break
			}
			count++
			add(Choice{Name: n, Source: source, path: filepath.Join(folder, f.Name())})
		}
		return nil
	}
	for _, b := range bundles {
		if err := scan(filepath.Join(b.Root, "themes"), "Mod · "+b.Name, func(c Choice) { byMod[c.Name] = append(byMod[c.Name], c) }); err != nil {
			return nil, err
		}
	}
	for name, all := range byMod {
		if len(all) == 1 {
			byName[name] = all[0]
		} else if _, has := byName[name]; !has {
			byName[name] = Choice{Name: name, Source: "Conflicting enabled mods"}
		}
	}
	if err := scan(user, "Profile", func(c Choice) { byName[c.Name] = c }); err != nil {
		return nil, err
	}
	rest := make([]Choice, 0, len(byName))
	for _, c := range byName {
		rest = append(rest, c)
	}
	sort.Slice(rest, func(i, j int) bool { return rest[i].Name < rest[j].Name })
	return append(base, rest...), nil
}

func List() ([]Choice, error) {
	dir, err := profile.Dir()
	if err != nil {
		return nil, err
	}
	bs, modErr := mods.Enabled()
	choices, err := catalog(filepath.Join(dir, "themes"), bs)
	return choices, errors.Join(err, modErr)
}

type Palette struct {
	Accent, Heading, Code, Dim, Hint     string
	Warning, Success, Error              string
	Rule, Panel, Selection, SelectedText string
	UserForeground                       string
}

func validHex(s string) string {
	if !strings.HasPrefix(s, "#") {
		return ""
	}
	for _, r := range s[1:] {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return ""
		}
	}
	switch len(s) {
	case 4, 5:
		return "#" + strings.Repeat(s[1:2], 2) + strings.Repeat(s[2:3], 2) + strings.Repeat(s[3:4], 2)
	case 7, 9:
		return s[:7]
	}
	return ""
}
func parse(data []byte) (Palette, error) {
	var file struct{ Colors map[string]json.RawMessage }
	if err := json.Unmarshal(data, &file); err != nil {
		return Palette{}, err
	}
	if len(file.Colors) == 0 {
		return Palette{}, errors.New("theme needs a colors object")
	}
	read := func(bg bool, keys ...string) string {
		for _, k := range keys {
			v := file.Colors[k]
			var s string
			if json.Unmarshal(v, &s) != nil {
				var style struct{ Fg, Bg string }
				if json.Unmarshal(v, &style) != nil {
					continue
				}
				s = style.Fg
				if bg {
					s = style.Bg
				}
			}
			if c := validHex(s); c != "" {
				return c
			}
		}
		return ""
	}
	p := Palette{
		UserForeground: read(false, "user.foreground"),
		Accent:         read(false, "accent", "user_card_marker", "focusBorder", "button.background", "link", "textLink.foreground"),
		Heading:        read(false, "heading", "agent_2", "textLink.foreground", "editor.foreground", "foreground"),
		Code:           read(false, "inline_code", "terminal.ansiCyan", "editor.foreground", "foreground"),
		Dim:            read(false, "dim", "statusline", "editorLineNumber.foreground", "descriptionForeground", "editor.foreground"),
		Hint:           read(false, "hint", "system_notice_text", "editor.foreground", "foreground"),
		Warning:        read(false, "warning", "editorWarning.foreground", "terminal.ansiYellow"),
		Success:        read(false, "success", "task_completed", "green", "terminal.ansiGreen"),
		Error:          read(false, "error", "red", "editorError.foreground", "terminal.ansiRed"),
		Rule:           read(false, "rule", "divider", "panel.border", "editorGroup.border", "editorLineNumber.foreground"),
		Panel:          read(true, "approval_button_inactive", "sideBar.background", "editor.lineHighlightBackground", "editor.background"),
		Selection:      read(true, "selected_completion", "list.activeSelectionBackground", "editor.selectionBackground"),
		SelectedText:   read(false, "selected_completion", "list.activeSelectionForeground", "editor.foreground"),
	}
	if p == (Palette{}) {
		return Palette{}, errors.New("no supported FX or VS Code interface colors")
	}
	return p, nil
}
func Resolve(name string, light bool) (Palette, error) {
	if name == "fx" || name == "off" {
		return Palette{}, nil
	}
	list, listErr := List()
	for _, c := range list {
		if c.Name != name {
			continue
		}
		if c.builtin {
			mode := "dark"
			if light {
				mode = "light"
			}
			data, err := shipped.ReadFile("builtin/" + c.Name + "-" + mode + ".json")
			if err != nil {
				return Palette{}, err
			}
			return parse(data)
		}
		if c.path == "" {
			return Palette{}, fmt.Errorf("%s: %s", name, c.Source)
		}
		f, err := os.Open(c.path)
		if err != nil {
			return Palette{}, err
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
		if err != nil {
			return Palette{}, err
		}
		if len(data) > 1<<20 {
			return Palette{}, errors.New("theme exceeds 1 MiB")
		}
		return parse(data)
	}
	return Palette{}, errors.Join(fmt.Errorf("unknown theme %q", name), listErr)
}

// Selection stores an optional author tint independently of the base theme.
type Selection struct {
	Theme    string `json:"theme"`
	UserTone string `json:"userTone,omitempty"`
}

var userTones = [...]struct{ name, dark, light string }{
	{"frost", "#A5BCCF", "#3C5972"},
	{"sage", "#A3BFB5", "#42685B"},
	{"bone", "#D1BA98", "#75562D"},
	{"lilac", "#B9ADD3", "#62527E"},
	{"rose", "#CCA4A8", "#824D59"},
	{"mono", "#F5F5F5", "#171717"},
}

func UserTones() []string {
	names := make([]string, len(userTones))
	for i, t := range userTones {
		names[i] = t.name
	}
	return names
}

func (s Selection) authorColor(light bool) (string, error) {
	if !validName.MatchString(s.Theme) {
		return "", errors.New("invalid theme name")
	}
	if s.UserTone == "" {
		return "", nil
	}
	for _, tone := range userTones {
		if tone.name == s.UserTone {
			if light {
				return tone.light, nil
			}
			return tone.dark, nil
		}
	}
	return "", fmt.Errorf("unknown user tone %q", s.UserTone)
}

func ResolveSelection(s Selection, light bool) (Palette, error) {
	color, err := s.authorColor(light)
	if err != nil {
		return Palette{}, err
	}
	p, err := Resolve(s.Theme, light)
	if err == nil && color != "" && s.Theme != "off" {
		p.UserForeground = color
	}
	return p, err
}

func ReadSelection() (Selection, error) {
	dir, err := profile.Dir()
	if err != nil {
		return Selection{}, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "theme.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return Selection{Theme: "fx"}, nil
	}
	if err != nil {
		return Selection{}, err
	}
	var s Selection
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		err = json.Unmarshal(data, &s)
	} else {
		err = json.Unmarshal(data, &s.Theme)
	}
	if err == nil {
		_, err = s.authorColor(false)
	}
	if err != nil {
		return Selection{}, err
	}
	return s, nil
}

func Selected() (string, error) {
	s, err := ReadSelection()
	return s.Theme, err
}

func SaveSelection(s Selection) error {
	if _, err := s.authorColor(false); err != nil {
		return err
	}
	dir, err := profile.Dir()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".theme-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	// Keep the original JSON string for profiles that only select a base theme.
	if s.UserTone == "" {
		err = json.NewEncoder(f).Encode(s.Theme)
	} else {
		err = json.NewEncoder(f).Encode(s)
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return profile.Replace(f.Name(), filepath.Join(dir, "theme.json"))
}

func Save(n string) error { return SaveSelection(Selection{Theme: n}) }
