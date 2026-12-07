package mods

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const usage = "dfx mod list [--json]\ndfx mod show NAME [--json]\ndfx mod add SOURCE [--yes]\ndfx mod update [NAME] [--yes]\ndfx mod enable|disable|remove NAME"

type planned struct {
	r        record
	manifest Manifest
	stage    string
}
type view struct {
	record
	Status      string   `json:"status"`
	Pinned      bool     `json:"pinned"`
	Kind        string   `json:"kind,omitempty"`
	Description string   `json:"description,omitempty"`
	Skills      []string `json:"skills,omitempty"`
	Agents      []string `json:"agents,omitempty"`
	Themes      []string `json:"themes,omitempty"`
	Providers   []string `json:"providers,omitempty"`
	Servers     []string `json:"mcp,omitempty"`
}

func details(r record, manifest Manifest, root string) view {
	v := view{record: r, Pinned: r.Ref != "", Description: manifest.Description, Status: "off", Providers: slices.Sorted(maps.Keys(manifest.Providers)), Servers: slices.Sorted(maps.Keys(manifest.MCP))}
	if r.On {
		v.Status = "on"
	}
	for folder, dst := range map[string]*[]string{"skills": &v.Skills, "agents": &v.Agents, "themes": &v.Themes} {
		entries, _ := os.ReadDir(filepath.Join(root, folder))
		for _, e := range entries {
			if folder == "themes" {
				if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
					*dst = append(*dst, strings.TrimSuffix(e.Name(), ".json"))
				}
				continue
			}
			if e.IsDir() {
				*dst = append(*dst, e.Name())
			}
		}
	}
	return v
}
func describe(v view) string {
	var s strings.Builder
	fmt.Fprintf(&s, "%s %s [%s]\n%s\nSource  %s", v.Name, v.Version, v.Status, v.Description, v.Source)
	if v.Ref != "" {
		fmt.Fprintf(&s, " @ %s", v.Ref)
	}
	if v.Commit != "" {
		fmt.Fprintf(&s, "\nCommit  %s", v.Commit)
	}
	fmt.Fprintf(&s, "\nSHA256  %s", v.Digest)
	for _, x := range []struct {
		label string
		items []string
	}{{"Skills", v.Skills}, {"Agents", v.Agents}, {"Themes", v.Themes}, {"Providers", v.Providers}, {"MCP", v.Servers}} {
		if len(x.items) > 0 {
			fmt.Fprintf(&s, "\n%s  %s", x.label, strings.Join(x.items, ", "))
		}
	}
	return s.String()
}

var envReferences = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z_0-9]*)`)

func keysSummary(m Manifest) string {
	var lines []string
	for _, section := range []struct {
		name string
		decl map[string]json.RawMessage
	}{{"MCP", m.MCP}, {"Provider", m.Providers}} {
		for _, name := range slices.Sorted(maps.Keys(section.decl)) {
			// Show the exact executable, arguments, URL and variable names without
			// printing environment or header values embedded in a declaration.
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(section.decl[name], &fields)
			for _, key := range []string{"command", "args", "url", "base_url", "auth", "oauth", "env", "environment", "headers", "header_env", "bearer_token_env"} {
				v := fields[key]
				if v == nil {
					continue
				}
				switch key {
				case "headers", "env", "environment":
					var env map[string]json.RawMessage
					_ = json.Unmarshal(v, &env)
					names := map[string]bool{}
					for _, value := range env {
						if section.name == "Provider" && key == "headers" {
							var header struct{ Env string }
							if json.Unmarshal(value, &header) == nil && header.Env != "" {
								names[header.Env] = true
							}
							continue
						}
						var str string
						if json.Unmarshal(value, &str) != nil {
							continue
						}
						for _, ref := range envReferences.FindAllStringSubmatch(str, -1) {
							names[ref[1]] = true
						}
					}
					v, _ = json.Marshal(struct {
						Keys  []string
						Reads []string
					}{slices.Sorted(maps.Keys(env)), slices.Sorted(maps.Keys(names))})
				case "auth", "oauth":
					var auth map[string]json.RawMessage
					_ = json.Unmarshal(v, &auth)
					details := map[string]json.RawMessage{}
					for _, k := range []string{"type", "command", "env", "client_id", "client_secret_env", "resource", "issuer", "scopes", "callback_port", "client_metadata_url"} {
						if auth[k] != nil {
							details[k] = auth[k]
						}
					}
					v, _ = json.Marshal(details)
				}
				var compact any
				if json.Unmarshal(v, &compact) == nil {
					v, _ = json.Marshal(compact)
				}
				lines = append(lines, fmt.Sprintf("%s %s %s  %s", section.name, name, key, string(v)))
			}
		}
	}
	return strings.Join(lines, "\n")
}
func jsonOut(v any) (string, error) { b, err := json.MarshalIndent(v, "", "  "); return string(b), err }

// Run serves both the TUI and CLI. Without --yes, a text-only client can
// confirm the exact reviewed revision with --accept and the displayed token.
func Run(ctx context.Context, workspace string, args []string, confirm func(string) bool) (string, error) {
	if len(args) == 0 {
		args = []string{"list"}
	}
	verb := args[0]
	var words []string
	yes, jout := false, false
	accepted := ""
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--yes", "-y":
			yes = true
		case "--json":
			jout = true
		case "--accept":
			if i+1 >= len(args) {
				return "", errors.New("missing approval token")
			}
			i++
			accepted = args[i]
		case "--help", "-h":
			return usage, nil
		default:
			words = append(words, args[i])
		}
	}
	dir, err := home()
	if err != nil {
		return "", err
	}
	if verb == "help" || verb == "--help" || verb == "-h" {
		return usage, nil
	}
	rs, err := readState(dir)
	if err != nil {
		return "", err
	}
	switch verb {
	case "list", "show":
		if verb == "list" && len(words) != 0 || verb == "show" && len(words) != 1 {
			return "", errors.New(usage)
		}
		items := []view{}
		for _, r := range ordered(rs) {
			if verb == "show" && r.Name != words[0] {
				continue
			}
			b, e := loadBundle(ctx, dir, r)
			v := view{record: r, Status: "broken", Pinned: r.Ref != ""}
			if e == nil {
				v = details(r, b.Manifest, b.Root)
			}
			items = append(items, v)
		}
		if verb == "show" {
			if len(items) == 0 {
				return "", errors.New("mod not found")
			}
			v := items[0]
			v.Kind = "mod_show"
			if jout {
				return jsonOut(v)
			}
			return describe(v), nil
		}
		if jout {
			return jsonOut(map[string]any{"kind": "mod_list", "count": len(items), "over_limit": false, "mods": items})
		}
		if len(items) == 0 {
			return "No installed mods. Use /mods add <folder-or-git-url>.", nil
		}
		var lines []string
		for _, v := range items {
			lines = append(lines, fmt.Sprintf("%-4s  %s  %s  %s", v.Status, v.Name, v.Version, v.Description))
		}
		return strings.Join(lines, "\n"), nil
	case "enable", "disable", "remove":
		if len(words) != 1 || !validName.MatchString(words[0]) {
			return "", errors.New(usage)
		}
		err = locked(dir, func() error {
			state, e := readState(dir)
			if e != nil {
				return e
			}
			r, ok := state[words[0]]
			if !ok {
				return errors.New("mod not found")
			}
			if verb == "remove" {
				delete(state, r.Name)
			} else {
				r.On = verb == "enable"
				if r.On {
					if _, e = loadBundle(ctx, dir, r); e != nil {
						return e
					}
				}
				state[r.Name] = r
			}
			if e = saveState(dir, state); e == nil {
				collect(dir, state)
			}
			return e
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s: %s", verb, words[0]), nil
	case "add", "update":
	default:
		return "", errors.New(usage)
	}
	if verb == "add" && len(words) != 1 || verb == "update" && len(words) > 1 {
		return "", errors.New(usage)
	}
	var sources []record
	if verb == "add" {
		sources = []record{{Source: words[0]}}
	} else if len(words) == 1 {
		r, ok := rs[words[0]]
		if !ok {
			return "", errors.New("mod not found")
		}
		sources = []record{r}
	} else {
		sources = ordered(rs)
	}
	if err = os.MkdirAll(filepath.Join(dir, "versions"), 0700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(dir, ".stage-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	var plans []planned
	var review []string
	for i, base := range sources {
		if base.Ref != "" {
			review = append(review, fmt.Sprintf("%s is pinned at %s.", base.Name, base.Ref))
			continue
		}
		part := filepath.Join(tmp, fmt.Sprint(i))
		if err = os.Mkdir(part, 0700); err != nil {
			return "", err
		}
		src, r, e := stageSource(ctx, workspace, dir, part, base.Source)
		if e != nil {
			return "", e
		}
		staged := filepath.Join(part, "files")
		if e = os.Mkdir(staged, 0700); e != nil {
			return "", e
		}
		var manifest bytes.Buffer
		r.Digest, e = treeDigest(ctx, src, staged, &manifest)
		if e != nil {
			return "", e
		}
		m, e := decode(manifest.Bytes())
		if e != nil {
			return "", e
		}
		r.Name, r.Version = m.Name, m.Version
		if verb == "add" {
			if _, exists := rs[r.Name]; exists {
				return "", errors.New("mod already installed; use update")
			}
		} else {
			if base.Name != r.Name {
				return "", errors.New("mod name changed at its source")
			}
			r.On = base.On
			if r == base {
				review = append(review, r.Name+" is current.")
				continue
			}
		}
		plans = append(plans, planned{r, m, staged})
		review = append(review, strings.TrimSpace(describe(details(r, m, staged))+"\n"+keysSummary(m)))
	}
	msg := strings.Join(review, "\n\n")
	if len(plans) == 0 {
		if msg == "" {
			msg = "No mods to update."
		}
		return msg, nil
	}
	sum := sha256.Sum256([]byte(verb + "\n" + msg))
	token := hex.EncodeToString(sum[:12])
	if accepted != "" && accepted != token {
		return "", errors.New("the mod changed since review; preview it again")
	}
	if !yes && accepted != token && (confirm == nil || !confirm(msg)) {
		quoted := verb
		for _, w := range words {
			quoted += " \"" + strings.ReplaceAll(w, "\"", "") + "\""
		}
		return fmt.Sprintf("%s\n\nTo approve these exact contents, run /mods %s --accept %s\nPowerShell: dfx mod %s --accept %s", msg, quoted, token, quoted, token), nil
	}
	err = locked(dir, func() error {
		state, e := readState(dir)
		if e != nil {
			return e
		}
		for _, p := range plans {
			if state[p.r.Name] != rs[p.r.Name] {
				return errors.New("mod changed in another window; review it again")
			}
		}
		for _, p := range plans {
			dest := versionDir(dir, p.r)
			if _, e = os.Stat(dest); errors.Is(e, os.ErrNotExist) {
				e = os.Rename(p.stage, dest)
			} else if e == nil {
				_, e = loadBundle(ctx, dir, p.r)
			}
			if e != nil {
				return e
			}
			state[p.r.Name] = p.r
		}
		if len(state) > 32 {
			return errors.New("at most 32 mods can be installed")
		}
		if e = saveState(dir, state); e == nil {
			collect(dir, state)
		}
		return e
	})
	if err != nil {
		return "", err
	}
	var lines []string
	for _, p := range plans {
		label := "Installed"
		if verb == "update" {
			label = "Updated"
		}
		lines = append(lines, fmt.Sprintf("%s %s (%s).", label, p.r.Name, p.r.Version))
	}
	return strings.Join(lines, "\n"), nil
}
