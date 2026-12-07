package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

func Manage(workspace, arg string) (string, error) {
	return ManageContext(context.Background(), workspace, arg)
}

// Administrative calls originate in the TUI. A test runs real commands, so it
// uses the same workspace grant, timeout and process-tree cancellation as a turn.
func ManageContext(ctx context.Context, workspace, arg string) (string, error) {
	c, err := paths(workspace)
	if err != nil {
		return "", err
	}
	verb, tail := nextWord(arg)
	if verb == "log" {
		return c.recentRuns(tail)
	}
	if verb == "revoke" || verb == "untrust" {
		if tail != "" {
			return "", errors.New("use /hooks untrust")
		}
		err := c.withStateLock(func() error {
			err := os.Remove(c.approval)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		})
		return "Workspace hook approval removed.", err
	}
	if err := readConfig(&c); err != nil {
		return "", err
	}
	items, err := c.commands()
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "No command hooks configured. Add .dfx/hooks.json in this workspace, then review it here.", nil
	}
	g, err := c.grant()
	if err != nil {
		return "", fmt.Errorf("read approval: %w; use /hooks revoke", err)
	}
	enabled := g.Digest == c.digest
	token := c.digest[:24]
	switch verb {
	case "", "list", "ls":
		if tail != "" {
			return "", errors.New("use /hooks list")
		}
		var view strings.Builder
		for _, h := range items {
			view.WriteString(describe(h, g.Disabled[h.ID] && enabled))
			view.WriteByte('\n')
		}
		if enabled {
			view.WriteString("\nEnabled for this workspace. /hooks revoke disables these commands.")
		} else {
			fmt.Fprintf(&view, "\nDisabled. Review commands and any scripts they invoke. To run these as your Windows user, enter /hooks trust %s", token)
		}
		return view.String(), nil
	case "show", "disable", "enable":
		var found *command
		for i := range items {
			if items[i].ID == tail {
				found = &items[i]
				break
			}
		}
		if found == nil {
			return "", fmt.Errorf("unknown hook ID %q; see /hooks list", tail)
		}
		if verb == "show" {
			return describe(*found, g.Disabled[tail] && enabled) + fmt.Sprintf("\nWorkspace trusted: %t", enabled), nil
		}
		err = c.withStateLock(func() error {
			current, err := c.grant()
			if err != nil {
				return err
			}
			if current.Digest != c.digest {
				return errors.New("review and trust the current hooks first with /hooks")
			}
			if current.Disabled == nil {
				current.Disabled = map[string]bool{}
			}
			if verb == "disable" {
				current.Disabled[tail] = true
			} else {
				delete(current.Disabled, tail)
			}
			return c.saveApproval(current)
		})
		return fmt.Sprintf("%s %sd for this workspace.", tail, verb), err
	case "trust":
		if tail != token {
			return "", errors.New("review the current commands with /hooks and use the exact trust token shown")
		}
		err = c.withStateLock(func() error {
			current, err := c.grant()
			if err != nil {
				return err
			}
			if current.Digest == c.digest {
				return nil
			}
			return c.saveApproval(grant{Workspace: c.dir, Digest: c.digest})
		})
		return "Enabled reviewed hook commands for this workspace. /hooks revoke disables them.", err
	case "test":
		if !enabled {
			return "", errors.New("/hooks test runs real commands; review and trust them first with /hooks")
		}
		return c.test(ctx, tail)
	default:
		return "", errors.New("use /hooks list, show ID, trust TOKEN, untrust, enable ID, disable ID, test EVENT or log")
	}
}

func nextWord(line string) (string, string) {
	line = strings.TrimSpace(line)
	i := strings.IndexAny(line, " \t\r\n")
	if i < 0 {
		return line, ""
	}
	return line[:i], strings.TrimSpace(line[i:])
}

func describe(h command, disabled bool) string {
	args := strconv.QuoteToASCII(h.Script)
	if h.Argv != nil {
		quoted := make([]string, len(h.Argv))
		for i, arg := range h.Argv {
			quoted[i] = strconv.QuoteToASCII(arg)
		}
		args = "[" + strings.Join(quoted, ", ") + "]"
	}
	var flags []string
	if disabled {
		flags = append(flags, "disabled")
	}
	if h.RequestedAsync {
		flags = append(flags, "async requested; runs synchronously")
	}
	failure := "continue"
	if h.BlockOnFailure {
		failure = "block"
	}
	return fmt.Sprintf("%s  %s  %s\n  source=%q  matcher=%q  timeout=%v  on_failure=%s\n  %s", h.ID, h.Event, strings.Join(flags, ", "), h.Source, h.Matcher, h.Timeout, failure, args)
}

func (c config) test(ctx context.Context, line string) (string, error) {
	event, rest := nextWord(line)
	field, ok := matchField[event]
	if !ok {
		return "", fmt.Errorf("unknown hook event %q", event)
	}
	input := map[string]any{}
	var match string
	for rest != "" {
		var flag string
		flag, rest = nextWord(rest)
		switch flag {
		case "--match":
			match, rest = nextWord(rest)
			if match == "" || field == "" {
				return "", fmt.Errorf("%s has no matcher or --match needs a value", event)
			}
		case "--input":
			if len(rest) > 1<<20 || json.Unmarshal([]byte(rest), &input) != nil || input == nil {
				return "", errors.New("--input needs a JSON object up to 1 MiB as the final argument")
			}
			rest = ""
		default:
			return "", errors.New("use /hooks test EVENT [--match VALUE] [--input JSON]")
		}
	}
	if match != "" {
		input[field] = match
	}
	input["hook_event_name"], input["cwd"], input["fx_surface"] = event, c.dir, "interactive"
	input["session_id"], input["transcript_path"], input["permission_mode"] = nil, nil, "ask"
	delete(input, "agent_id")
	delete(input, "fx_turn_id")
	out, err := Dispatch(ctx, c.dir, event, input)
	if err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(out, "", "  ")
	return string(b), err
}

// Lock a separate, stable file. The permission record is replaced atomically.
func (c config) withStateLock(fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(c.approval), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(c.approval+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{}); err != nil {
		return err
	}
	return fn()
}

type runEntry struct {
	Time     time.Time `json:"time"`
	Event    string    `json:"event"`
	Ran      int       `json:"ran"`
	Decision string    `json:"decision"`
}

func (c config) logRun(event string, ran int, o Outcome) error {
	action := o.Decision.String()
	if o.Stop != "" {
		action = "stop"
	} else if o.Continue != "" {
		action = "continue"
	}
	entry := runEntry{time.Now().UTC(), event, ran, action}
	return c.withStateLock(func() error {
		path := c.approval + ".log"
		if info, err := os.Stat(path); err == nil && info.Size() >= 256<<10 {
			if err := os.Rename(path, path+".1"); err != nil {
				return err
			}
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		err = json.NewEncoder(f).Encode(entry)
		return errors.Join(err, f.Close())
	})
}

func (c config) recentRuns(tail string) (string, error) {
	limit := 20
	if tail != "" {
		flag, raw := nextWord(tail)
		var err error
		limit, err = strconv.Atoi(raw)
		if flag != "--limit" || err != nil || limit < 1 || limit > 1000 {
			return "", errors.New("use /hooks log [--limit 1..1000]")
		}
	}
	var rows []string
	err := c.withStateLock(func() error {
		for _, path := range []string{c.approval + ".log.1", c.approval + ".log"} {
			b, err := readRunLog(path)
			if err != nil {
				return err
			}
			for line := range strings.SplitSeq(string(b), "\n") {
				var r runEntry
				if json.Unmarshal([]byte(line), &r) == nil {
					rows = append(rows, fmt.Sprintf("%s  %-18s  %d hook(s)  %s", r.Time.Local().Format(time.DateTime), r.Event, r.Ran, r.Decision))
				}
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "No hook runs recorded for this workspace.", nil
	}
	return strings.Join(rows[max(0, len(rows)-limit):], "\n"), nil
}
func readRunLog(path string) ([]byte, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 257<<10))
}
