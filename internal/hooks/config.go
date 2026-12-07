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
	"slices"
	"sort"
	"strconv"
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
var names = regexp.MustCompile("^[a-zA-Z0-9_:-]+(\\|[a-zA-Z0-9_:-]+)*$")

type command struct {
	Event, Matcher, ID, Script string
	BlockOnFailure             bool
	Argv                       []string
	Timeout                    time.Duration
	Match                      *regexp.Regexp
}
type source struct {
	name string
	data []byte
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
	fmt.Fprintf(hash, "%q %d:%d:%d:%d\n", strings.ToLower(c.dir), info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.Nanoseconds())
	for _, name := range []string{filepath.Join(home, "hooks.json"), filepath.Join(".fx", "hooks.json"), filepath.Join(".dfx", "hooks.json")} {
		var f *os.File
		if filepath.IsAbs(name) {
			f, err = os.Open(name)
		} else {
			f, err = root.Open(name)
			name = filepath.Join(c.dir, name)
		}
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		inf, statErr := f.Stat()
		if statErr != nil || !inf.Mode().IsRegular() {
			f.Close()
			return fmt.Errorf("hook source %q must be a regular file", name)
		}
		data, e := io.ReadAll(io.LimitReader(f, (512<<10)+1))
		f.Close()
		if e != nil {
			return e
		}
		if len(data) > 512<<10 {
			return fmt.Errorf("hook source %q exceeds 512 KiB", name)
		}
		fmt.Fprintf(hash, "%q %x\n", strings.ToLower(name), sha256.Sum256(data))
		c.sources = append(c.sources, source{name, data})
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
	decoder.DisallowUnknownFields()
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
				if v.Async {
					return nil, errors.New("only synchronous command hooks are supported")
				}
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
				out = append(out, h)
			}
		}
	}
	return out, nil
}
func (c config) trustedDigest() (string, error) {
	b, err := os.ReadFile(c.approval)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	b, err = winsecret.Seal(b, false)
	if err != nil {
		return "", err
	}
	workspace, digest, ok := strings.Cut(string(b), "\x00")
	if !ok || !strings.EqualFold(workspace, c.dir) || len(digest) != 64 {
		return "", errors.New("invalid hook approval")
	}
	return digest, nil
}
func (c config) saveApproval() error {
	b, err := winsecret.Seal([]byte(c.dir+"\x00"+c.digest), true)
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
func Manage(workspace, arg string) (string, error) {
	c, err := paths(workspace)
	if err != nil {
		return "", err
	}
	words := strings.Fields(arg)
	if slices.Equal(words, []string{"revoke"}) {
		err = os.Remove(c.approval)
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		return "Workspace hook approval removed.", err
	}
	if err = readConfig(&c); err != nil {
		return "", err
	}
	if len(c.sources) == 0 {
		return "No hook files found. Add .dfx/hooks.json in this workspace, then review it here.", nil
	}
	var view strings.Builder
	total := 0
	for _, s := range c.sources {
		items, err := parse(s)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&view, "%q\n", s.name)
		for _, v := range items {
			args := strconv.QuoteToASCII(v.Script)
			if v.Argv != nil {
				quoted := make([]string, len(v.Argv))
				for i, arg := range v.Argv {
					quoted[i] = strconv.QuoteToASCII(arg)
				}
				args = "[" + strings.Join(quoted, ", ") + "]"
			}
			failure := "continue"
			if v.BlockOnFailure {
				failure = "block"
			}
			fmt.Fprintf(&view, "  %s  matcher=%q  timeout=%v  on_failure=%s  %s\n", v.Event, v.Matcher, v.Timeout, failure, args)
		}
		total += len(items)
	}
	if total == 0 {
		return "No command hooks configured.", nil
	}
	token := c.digest[:24]
	if len(words) > 0 {
		if !slices.Equal(words, []string{"trust", token}) {
			return "", errors.New("review the current commands with /hooks and use the exact trust token shown")
		}
		if err := c.saveApproval(); err != nil {
			return "", err
		}
		return "Enabled reviewed hook commands for this workspace. /hooks revoke disables them.", nil
	}
	approved, err := c.trustedDigest()
	if err != nil {
		return "", fmt.Errorf("read approval: %w; use /hooks revoke", err)
	}
	if approved == c.digest {
		view.WriteString("\nEnabled for this workspace. /hooks revoke disables these commands.")
	} else {
		fmt.Fprintf(&view, "\nDisabled. Review commands and any scripts they invoke. To run these as your Windows user, enter /hooks trust %s", token)
	}
	return view.String(), nil
}
