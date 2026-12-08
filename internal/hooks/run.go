package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"deltafx/internal/winproc"
)

// Keep draining both pipes even after their respective retention limits.
type output struct {
	buf      bytes.Buffer
	overflow bool
	limit    int
}

func (b *output) Write(p []byte) (int, error) {
	n := min(len(p), b.limit-b.buf.Len())
	b.buf.Write(p[:n])
	b.overflow = b.overflow || n < len(p)
	return len(p), nil
}

// Run validates the workspace grant against the exact bytes it executes. A
// project with no grant does not even have its hook configuration read.
func Run(ctx context.Context, workspace, event string, input map[string]any) error {
	outcome, err := Dispatch(ctx, workspace, event, input)
	if err != nil {
		return err
	}
	return outcome.Blocked()
}

func Dispatch(ctx context.Context, workspace, event string, input map[string]any) (Outcome, error) {
	return dispatch(ctx, workspace, event, input, false)
}

// DispatchNative runs dfx-owned hooks. Claude Code runs hooks from Claude
// settings itself, including those matching the names of dfx MCP tools.
// The original grant is still validated against all the files it approved.
func DispatchNative(ctx context.Context, workspace, event string, input map[string]any) (Outcome, error) {
	return dispatch(ctx, workspace, event, input, true)
}

func dispatch(ctx context.Context, workspace, event string, input map[string]any, native bool) (Outcome, error) {
	var outcome Outcome
	c, err := paths(workspace)
	if err != nil {
		return outcome, err
	}
	g, err := c.grant()
	if err != nil {
		return outcome, fmt.Errorf("hook approval unreadable; use /hooks revoke: %w", err)
	}
	if g.Digest == "" {
		return outcome, nil
	}
	if err = readConfig(&c); err != nil {
		return outcome, err
	}
	if g.Digest != c.digest {
		return outcome, errors.New("hook files changed. Review /hooks to trust them again, or use /hooks revoke")
	}
	if native {
		c.sources = slices.DeleteFunc(c.sources, func(s source) bool { return s.claude })
	}
	value, _ := input[matchField[event]].(string)
	items, err := c.commands()
	if err != nil {
		return Outcome{}, err
	}
	var ran int
	for _, item := range items {
		if g.Disabled[item.ID] || item.Event != event || !item.matches(value) {
			continue
		}
		ran++
		answer, err := invokeResult(ctx, c.dir, item, input)
		if ctx.Err() != nil {
			return Outcome{}, ctx.Err()
		}
		if err != nil {
			msg := fmt.Sprintf("%s hook %q: %v", event, item.ID, err)
			answer = Outcome{Notices: []string{msg}}
			if item.BlockOnFailure && canDeny(event) {
				answer.Decision, answer.Reason = Deny, msg
			}
		}
		outcome.merge(answer)
	}
	if ran > 0 {
		if err := c.logRun(event, ran, outcome); err != nil {
			outcome.Notices = append(outcome.Notices, "Could not record hook run: "+err.Error())
		}
	}
	return outcome, nil
}
func invoke(parent context.Context, dir string, h command, input map[string]any) error {
	out, err := invokeResult(parent, dir, h, input)
	if err != nil {
		return err
	}
	return out.Blocked()
}
func invokeResult(parent context.Context, dir string, h command, input map[string]any) (Outcome, error) {
	ctx, cancel := context.WithTimeout(parent, h.Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	data, err := json.Marshal(input)
	if err != nil {
		return Outcome{}, err
	}
	argv := h.Argv
	if h.Script != "" {
		argv = []string{filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", h.Script}
	} else if strings.ContainsAny(argv[0], `/\`) && !filepath.IsAbs(argv[0]) {
		argv = append([]string(nil), argv...)
		argv[0] = filepath.Join(dir, argv[0])
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	// Isolate hook scope from any outer FX process, then provide the same
	// project, event and session variables as the FX command protocol.
	cmd.Env = []string{}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(name) {
		case "AI_AGENT", "FX_SESSION_ID", "FX_HOOK_EVENT", "FX_PROJECT_DIR", "CLAUDE_PROJECT_DIR":
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	cmd.Env = append(cmd.Env, "AI_AGENT=fx", "FX_HOOK_EVENT="+h.Event, "FX_PROJECT_DIR="+dir, "CLAUDE_PROJECT_DIR="+dir)
	if session, ok := input["session_id"].(string); ok && session != "" {
		cmd.Env = append(cmd.Env, "FX_SESSION_ID="+session)
	}
	cmd.Stdin = bytes.NewReader(append(data, '\n'))
	out, diagnostic := output{limit: 1 << 20}, output{limit: 64 << 10}
	cmd.Stdout = &out
	cmd.Stderr = &diagnostic
	release, err := winproc.StartTree(cmd)
	if err != nil {
		return Outcome{}, err
	}
	stop := sync.OnceFunc(release)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-ctx.Done():
		stop()
		<-done
		return Outcome{}, ctx.Err()
	}
	if out.overflow || diagnostic.overflow {
		return Outcome{}, errors.New("hook output exceeds 1 MiB stdout or 64 KiB stderr")
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return Outcome{}, err
		}
		message := strings.TrimSpace(diagnostic.buf.String())
		if exit.ExitCode() == 2 {
			if (h.Event == "Stop" || h.Event == "SubagentStop") && out.buf.Len() == 0 && missingScript(message) {
				return Outcome{}, errors.New(message)
			}
			return onBlock(h.Event, message), nil
		}
		if h.BlockOnFailure || !json.Valid(out.buf.Bytes()) {
			return Outcome{}, fmt.Errorf("exit %d: %s", exit.ExitCode(), orDefault(message, err.Error()))
		}
	}
	return parseOutput(h.Event, out.buf.Bytes())
}
