// Package hooks runs explicitly trusted local FX command hooks on Windows.
package hooks

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"deltafx/internal/profile"
	"deltafx/internal/winsecret"
	"golang.org/x/sys/windows"
)

var matchField = map[string]string{
	"SessionStart": "source", "SessionEnd": "reason", "UserPromptSubmit": "", "InstructionsLoaded": "load_reason",
	"PreModelRequest": "", "PostModelRequest": "", "PreToolUse": "tool_name", "PermissionRequest": "tool_name", "PermissionDenied": "tool_name",
	"PostToolUse": "tool_name", "PostToolUseFailure": "tool_name", "PostToolBatch": "", "Stop": "", "StopFailure": "", "Interrupt": "",
	"PreCompact": "trigger", "PostCompact": "trigger",
	"SubagentStart": "", "SubagentStop": "", "Notification": "notification_type", "ConfigChange": "source", "PreModelSwitch": "", "PostModelSwitch": "",
}
var validID = regexp.MustCompile("^[A-Za-z0-9_.:-]{1,128}$")
var names = regexp.MustCompile("^[a-zA-Z0-9_:-]+(\\|[a-zA-Z0-9_:-]+)*$")

type command struct {
	Event, Matcher, ID, Script, Source string
	BlockOnFailure, RequestedAsync     bool
	Argv                               []string
	Timeout                            time.Duration
	Match                              *regexp.Regexp
}
type source struct {
	name   string
	data   []byte
	claude bool
}
type config struct {
	dir, approval, digest string
	sources               []source
}

func paths(workspace string) (config, error) {
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return config{}, err
	}
	dir, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return config{}, err
	}
	home, err := profile.Dir()
	if err != nil {
		return config{}, err
	}
	key := sha256.Sum256([]byte(strings.ToLower(dir)))
	return config{dir: dir, approval: filepath.Join(home, "hook-trust", fmt.Sprintf("%x.bin", key))}, nil
}
func readConfig(c *config) error {
	home, err := profile.Dir()
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	folder, err := root.Open(".")
	if err != nil {
		return err
	}
	defer folder.Close()
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(windows.Handle(folder.Fd()), &info); err != nil {
		return err
	}
	hash := sha256.New()
	// A grant reviewed by the observer-only implementation cannot authorize rewrites or tool approval.
	fmt.Fprintln(hash, "FX hook response protocol v2")
	fmt.Fprintf(hash, "%q %d:%d:%d:%d\n", strings.ToLower(c.dir), info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.Nanoseconds())
	type candidate struct{ name, layer string }
	candidates := []candidate{{filepath.Join(home, "hooks.json"), "profile"}, {filepath.Join(".fx", "hooks.json"), "project"}, {filepath.Join(".dfx", "hooks.json"), "project"}}
	seen := map[string]bool{}
	for i := 0; i < len(candidates); i++ {
		entry := candidates[i]
		name := entry.name
		absolute := name
		if !filepath.IsAbs(name) {
			absolute = filepath.Join(c.dir, name)
		}
		key := strings.ToLower(absolute)
		if seen[key] {
			continue
		}
		seen[key] = true
		var f *os.File
		if filepath.IsAbs(name) {
			f, err = os.Open(name)
		} else {
			f, err = root.Open(name)
		}
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		inf, err := f.Stat()
		if err != nil || !inf.Mode().IsRegular() {
			f.Close()
			return fmt.Errorf("hook source %q must be a regular file", absolute)
		}
		data, err := io.ReadAll(io.LimitReader(f, (512<<10)+1))
		f.Close()
		if err != nil {
			return err
		}
		if len(data) > 512<<10 {
			return fmt.Errorf("hook source %q exceeds 512 KiB", absolute)
		}
		var doc struct {
			Hooks          json.RawMessage
			ClaudeSettings bool `json:"claude_settings"`
			Workspaces     map[string]struct{ Hooks json.RawMessage }
		}
		if err = json.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("read %s: %w", absolute, err)
		}
		if entry.layer == "profile" && doc.ClaudeSettings {
			userHome, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			candidates = append(candidates, candidate{filepath.Join(userHome, ".claude", "settings.json"), "claude"}, candidate{filepath.Join(".claude", "settings.json"), "claude"}, candidate{filepath.Join(".claude", "settings.local.json"), "claude"})
		}
		if entry.layer == "claude" && doc.Hooks == nil {
			continue
		}
		fmt.Fprintf(hash, "%q %x\n", key, sha256.Sum256(data))
		add := func(label string, groups json.RawMessage) {
			wrapped := append([]byte(`{"hooks":`), groups...)
			wrapped = append(wrapped, '}')
			c.sources = append(c.sources, source{name: label, data: wrapped, claude: entry.layer == "claude"})
		}
		if doc.Hooks != nil {
			add(absolute, doc.Hooks)
		}
		if entry.layer == "profile" {
			// Different spellings of the same workspace retain a deterministic load order.
			var keys []string
			for path := range doc.Workspaces {
				if filepath.IsAbs(path) && strings.EqualFold(filepath.Clean(path), c.dir) {
					keys = append(keys, path)
				}
			}
			sort.Strings(keys)
			for _, path := range keys {
				if h := doc.Workspaces[path].Hooks; h != nil {
					add(absolute+" ["+path+"]", h)
				}
			}
		}
	}
	c.digest = fmt.Sprintf("%x", hash.Sum(nil))
	return nil
}
func parse(s source) ([]command, error) {
	var doc struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher,omitempty"`
			Hooks   []struct {
				Type, ID  string
				Command   json.RawMessage
				Args      []string
				Timeout   *float64
				OnFailure string `json:"on_failure"`
				Failure   string `json:"onFailure"`
				Async     bool   `json:"async"`
			}
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(s.data))
	// Claude settings may also carry CLI-specific command metadata.
	if err := decoder.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%s: %w", s.name, err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("%s: unexpected trailing data", s.name)
	}
	var keys []string
	for name := range doc.Hooks {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	var out []command
	for _, name := range keys {
		field, ok := matchField[name]
		if !ok {
			return nil, fmt.Errorf("%s: unsupported hook event %q", s.name, name)
		}
		for _, group := range doc.Hooks[name] {
			if len(group.Matcher) > 1024 {
				return nil, fmt.Errorf("%s: matcher exceeds 1024 bytes", name)
			}
			var match *regexp.Regexp
			if group.Matcher != "" && group.Matcher != "*" {
				if field == "" {
					return nil, fmt.Errorf("%s does not accept a matcher", name)
				}
				expr := group.Matcher
				if names.MatchString(expr) {
					expr = "^(" + expr + ")$"
				}
				var err error
				match, err = regexp.Compile(expr)
				if err != nil {
					return nil, err
				}
			}
			for _, v := range group.Hooks {
				if v.Type != "command" {
					return nil, fmt.Errorf("%s: expected a command hook", name)
				}
				h := command{Event: name, ID: v.ID, Matcher: group.Matcher, Timeout: time.Minute, Match: match}
				h.RequestedAsync = v.Async
				if v.OnFailure != "" && v.Failure != "" && v.OnFailure != v.Failure {
					return nil, errors.New("on_failure and onFailure disagree")
				}
				failure := v.OnFailure
				if failure == "" {
					failure = v.Failure
				}
				switch failure {
				case "", "continue", "proceed":
				case "block":
					h.BlockOnFailure = true
				default:
					return nil, errors.New("on_failure must be block or continue")
				}
				if v.Timeout != nil {
					if *v.Timeout <= 0 {
						return nil, errors.New("hook timeout must be positive")
					}
					h.Timeout = max(time.Millisecond, time.Duration(min(*v.Timeout, 600)*float64(time.Second)))
				}
				if json.Unmarshal(v.Command, &h.Script) == nil && h.Script != "" {
					if v.Args != nil {
						h.Argv = append([]string{h.Script}, v.Args...)
						h.Script = ""
					}
				} else {
					if v.Args != nil || json.Unmarshal(v.Command, &h.Argv) != nil || len(h.Argv) == 0 || h.Argv[0] == "" {
						return nil, errors.New("hook command must be PowerShell text or an argv array")
					}
				}
				if len(out) >= 256 {
					return nil, errors.New("hook file exceeds 256 commands")
				}
				h.Source = s.name
				if h.ID == "" {
					key := sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d", s.name, name, len(out))))
					h.ID = fmt.Sprintf("%s-%x", name, key[:5])
				}
				if !validID.MatchString(h.ID) {
					return nil, fmt.Errorf("%s: invalid hook ID %q", s.name, h.ID)
				}
				out = append(out, h)
			}
		}
	}
	return out, nil
}

type grant struct {
	Workspace string
	Digest    string
	Disabled  map[string]bool
}

func (c config) grant() (grant, error) {
	var g grant
	b, err := os.ReadFile(c.approval)
	if errors.Is(err, os.ErrNotExist) {
		return g, nil
	}
	if err != nil {
		return g, err
	}
	b, err = winsecret.Seal(b, false)
	if err != nil {
		return g, err
	}
	if err = json.Unmarshal(b, &g); err != nil {
		// Previous versions stored a path and digest separated by NUL.
		var ok bool
		g.Workspace, g.Digest, ok = strings.Cut(string(b), "\x00")
		if !ok {
			return grant{}, errors.New("invalid hook approval")
		}
	}
	if !strings.EqualFold(g.Workspace, c.dir) || len(g.Digest) != 64 {
		return grant{}, errors.New("invalid hook approval")
	}
	return g, nil
}

func (c config) saveApproval(g grant) error {
	b, err := json.Marshal(g)
	if err != nil {
		return err
	}
	b, err = winsecret.Seal(b, true)
	if err != nil {
		return err
	}
	dir := filepath.Dir(c.approval)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".grant-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return profile.Replace(f.Name(), c.approval)
}
func (c config) commands() ([]command, error) {
	var all []command
	seen := map[string]bool{}
	for _, src := range c.sources {
		items, err := parse(src)
		if err != nil {
			return nil, err
		}
		for _, h := range items {
			if seen[h.ID] {
				return nil, fmt.Errorf("hook ID %q appears twice", h.ID)
			}
			seen[h.ID] = true
		}
		all = append(all, items...)
	}
	return all, nil
}

var toolAliases = map[string][]string{
	"shell": {"Bash"}, "read_file": {"Read"}, "edit_file": {"Edit", "MultiEdit"}, "write_file": {"Write"}, "glob_files": {"Glob"}, "grep_files": {"Grep"},
	"web_fetch": {"WebFetch"}, "web_search": {"WebSearch"}, "subagent": {"Task", "Agent"}, "ask_user_question": {"AskUserQuestion"}, "skill": {"Skill"},
}

func (h command) matches(value string) bool {
	if h.Match == nil || h.Match.MatchString(value) {
		return true
	}
	if matchField[h.Event] == "tool_name" {
		for _, alias := range toolAliases[value] {
			if h.Match.MatchString(alias) {
				return true
			}
		}
	}
	return false
}
