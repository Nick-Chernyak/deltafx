package engine

import (
	"crypto/sha256"
	"deltafx/internal/profile"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"deltafx/internal/conversation"
	"golang.org/x/sys/windows"
)

type allowRule struct {
	Scope     string `json:"scope"`
	Tool      string `json:"tool"`
	Arguments string `json:"arguments"`
}

func (r allowRule) id() string {
	h := sha256.Sum256([]byte(r.Scope + "\x00" + r.Tool + "\x00" + r.Arguments))
	return fmt.Sprintf("%x", h[:8])
}
func allowScope(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	return strings.ToLower(dir), nil
}
func (r allowRule) group() string {
	switch r.Tool {
	case "shell":
		return "commands"
	case "web_fetch":
		return "urls"
	default:
		return "tools"
	}
}

// Rules only bind known operations with fully specified arguments. Other
// operations (MCP, interactive shells, searches, workers) keep their own review.
func exactRule(scope string, call conversation.Call) (allowRule, error) {
	var empty allowRule
	if len(call.Arguments) > 8192 {
		return empty, errors.New("arguments exceed the 8 KiB rule limit")
	}
	var a map[string]*string
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
		return empty, errors.New("exact rules require a JSON object with string arguments")
	}
	valid := func(keys ...string) bool {
		if len(a) != len(keys) {
			return false
		}
		for _, k := range keys {
			if a[k] == nil {
				return false
			}
		}
		return true
	}
	switch call.Name {
	case "shell":
		if v, ok := a["action"]; ok && (v == nil || *v != "run") {
			return empty, errors.New("only shell run can be remembered")
		}
		if v, ok := a["cwd"]; ok && v != nil && (*v == "" || *v == ".") {
			delete(a, "cwd")
		}
		action := "run"
		if a == nil {
			a = map[string]*string{}
		}
		a["action"] = &action
		if !valid("action", "command") || strings.TrimSpace(*a["command"]) == "" {
			return empty, errors.New("use a noninteractive command in the workspace root with default shell settings")
		}
	case "write_file", "edit_file":
		validArgs := valid("path", "content") && call.Name == "write_file" || valid("path", "old_string", "new_string") && call.Name == "edit_file"
		if !validArgs || !filepath.IsLocal(*a["path"]) || filepath.Clean(*a["path"]) == "." || strings.Contains(*a["path"], ":") {
			return empty, errors.New("supply the workspace-relative path and exact file arguments")
		}
	case "web_fetch":
		if !valid("url") {
			return empty, errors.New("supply a single url argument")
		}
		u, err := url.Parse(*a["url"])
		if err != nil || publicURL(u) != nil {
			return empty, errors.New("use an exact public HTTP(S) URL")
		}
	default:
		return empty, errors.New("remembered rules support shell, write_file, edit_file and web_fetch")
	}
	b, err := json.Marshal(a)
	return allowRule{scope, call.Name, string(b)}, err
}

// A user may open an ancestor of their profile as a workspace. File tools
// still cannot edit the approval store, including via Windows aliases.
func protectAllowlist(parent *os.File, base string, target *os.File) error {
	path, err := allowPath()
	if err != nil {
		return err
	}
	profileDir, err := os.Stat(filepath.Dir(path))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	dir, err := parent.Stat()
	if err != nil {
		return err
	}
	if os.SameFile(dir, profileDir) && (strings.EqualFold(base, filepath.Base(path)) || strings.EqualFold(base, filepath.Base(path)+".lock")) {
		return errors.New("manage saved approvals through /allowlist")
	}
	if target != nil {
		info, err := target.Stat()
		if err != nil {
			return err
		}
		for _, p := range []string{path, path + ".lock"} {
			guard, err := os.Stat(p)
			if err == nil && os.SameFile(info, guard) {
				return errors.New("manage saved approvals through /allowlist")
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

type ruleStore struct {
	Version int         `json:"version"`
	Rules   []allowRule `json:"rules"`
}

func allowPath() (string, error) {
	dir, err := ProfileDir()
	return filepath.Join(dir, "allowlist.json"), err
}
func readRules(path string) (ruleStore, error) {
	var f ruleStore
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return f, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, os.ErrNotExist) {
		return ruleStore{Version: 1}, nil
	}
	if err != nil {
		return f, err
	}
	file := os.NewFile(uintptr(h), path)
	defer file.Close()
	b, err := io.ReadAll(file)
	if err != nil {
		return f, err
	}
	if err = json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("read allowlist: %w", err)
	}
	if f.Version != 1 {
		return f, errors.New("unrecognized allowlist version")
	}
	return f, nil
}
func isAllowed(r allowRule) (bool, error) {
	path, err := allowPath()
	if err != nil {
		return false, err
	}
	f, err := readRules(path)
	if err != nil {
		return false, err
	}
	if slices.Contains(f.Rules, r) {
		return true, nil
	}
	r.Scope = "global"
	return slices.Contains(f.Rules, r), nil
}
func changeRules(fn func(*ruleStore) error) error {
	path, err := allowPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	l, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer l.Close()
	if err = windows.LockFileEx(windows.Handle(l.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{}); err != nil {
		return err
	}
	f, err := readRules(path)
	if err != nil {
		return err
	}
	if err = fn(&f); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".allowlist-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = json.NewEncoder(tmp).Encode(f); err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return profile.Replace(tmp.Name(), path)
}
func remember(r allowRule) error {
	return changeRules(func(f *ruleStore) error {
		if !slices.Contains(f.Rules, r) {
			f.Rules = append(f.Rules, r)
		}
		return nil
	})
}

const allowUsage = `/allowlist view [effective | workspace | global]
/allowlist [workspace | global] add command <exact command>
/allowlist [workspace | global] add url <exact URL>
/allowlist [workspace | global] add tool <name> <exact JSON>
/allowlist [workspace | global] remove <rule ID>
/allowlist [workspace | global] reset <commands | tools | urls | all>

New rules default to this workspace. Shell commands use its root and default settings. File rules bind both the path and content. External searches and MCP tools request approval each time.`

func ruleWord(s string) (string, string) {
	s = strings.TrimSpace(s)
	i := strings.IndexFunc(s, unicode.IsSpace)
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimSpace(s[i:])
}
func parseUserRule(scope, kind, arg string) (allowRule, error) {
	tool := kind
	var args []byte
	switch kind {
	case "command", "url":
		if unquoted, err := strconv.Unquote(arg); err == nil {
			arg = unquoted
		}
		k := "command"
		tool = "shell"
		if kind == "url" {
			k = "url"
			tool = "web_fetch"
		}
		args, _ = json.Marshal(map[string]string{k: arg})
	case "tool":
		tool, arg = ruleWord(arg)
		args = []byte(arg)
	default:
		return allowRule{}, errors.New("use command, url or tool followed by the exact arguments")
	}
	return exactRule(scope, conversation.Call{Name: tool, Arguments: args})
}

func ManageAllowlist(workspace, arg string) (string, error) {
	ws, err := allowScope(workspace)
	if err != nil {
		return "", err
	}
	scope := ws
	op, rest := ruleWord(arg)
	if op == "workspace" || op == "global" {
		if op == "global" {
			scope = "global"
		}
		op, rest = ruleWord(rest)
	}
	if op == "" || op == "view" {
		path, err := allowPath()
		if err != nil {
			return "", err
		}
		f, err := readRules(path)
		if err != nil {
			return "", err
		}
		mode := rest
		if mode == "" {
			mode = "effective"
			if scope == "global" {
				mode = "global"
			}
		}
		if mode != "workspace" && mode != "global" && mode != "effective" {
			return "", errors.New(allowUsage)
		}
		var lines []string
		for _, r := range f.Rules {
			label := "workspace"
			if r.Scope == "global" {
				label = "global"
			} else if r.Scope != ws {
				continue
			}
			if mode == "effective" || mode == label {
				lines = append(lines, fmt.Sprintf("%s  %s  %s %s", r.id(), label, r.Tool, r.Arguments))
			}
		}
		slices.Sort(lines)
		if len(lines) == 0 {
			lines = append(lines, "No saved rules for this scope.")
		}
		return strings.Join(lines, "\n") + "\n\n" + allowUsage, nil
	}
	if op == "help" {
		return allowUsage, nil
	}
	kind, value := ruleWord(rest)
	switch op {
	case "add":
		r, err := parseUserRule(scope, kind, value)
		if err != nil {
			return "", err
		}
		if err = remember(r); err != nil {
			return "", err
		}
		return "Saved exact rule " + r.id() + " · " + r.Tool + " " + r.Arguments, nil
	case "remove", "reset":
		if kind == "" || value != "" || op == "reset" && !slices.Contains([]string{"commands", "tools", "urls", "all"}, kind) {
			return "", errors.New(allowUsage)
		}
		count := 0
		err := changeRules(func(f *ruleStore) error {
			f.Rules = slices.DeleteFunc(f.Rules, func(r allowRule) bool {
				remove := r.Scope == scope && (op == "remove" && kind == r.id() || op == "reset" && (kind == "all" || kind == r.group()))
				if remove {
					count++
				}
				return remove
			})
			if op == "remove" && count == 0 {
				return errors.New("no matching rule in that scope")
			}
			return nil
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Removed %d rule(s).", count), nil
	default:
		return "", errors.New(allowUsage)
	}
}
