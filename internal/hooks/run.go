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
	"strings"
	"sync"

	"deltafx/internal/winproc"
)

// Keep draining large output while retaining only the first 32 KiB.
type output struct {
	buf      bytes.Buffer
	overflow bool
}

func (b *output) Write(p []byte) (int, error) {
	n := min(len(p), 32<<10-b.buf.Len())
	b.buf.Write(p[:n])
	b.overflow = b.overflow || n < len(p)
	return len(p), nil
}

// Run validates the workspace grant against the exact bytes it executes. A
// project with no grant does not even have its hook configuration read.
func Run(ctx context.Context, workspace, event string, input map[string]any) error {
	c, err := paths(workspace)
	if err != nil {
		return err
	}
	approved, err := c.trustedDigest()
	if err != nil {
		return fmt.Errorf("hook approval unreadable; use /hooks revoke: %w", err)
	}
	if approved == "" {
		return nil
	}
	if err = readConfig(&c); err != nil {
		return err
	}
	if approved != c.digest {
		return errors.New("hook files changed. Review /hooks to trust them again, or use /hooks revoke")
	}
	field := matchField[event]
	value, _ := input[field].(string)
	for _, s := range c.sources {
		items, err := parse(s)
		if err != nil {
			return err
		}
		for _, item := range items {
			if item.Event != event || (item.Match != nil && !item.Match.MatchString(value)) {
				continue
			}
			if err = invoke(ctx, c.dir, item, input); err != nil {
				return fmt.Errorf("%s hook %q: %w", event, item.ID, err)
			}
		}
	}
	return nil
}
func invoke(parent context.Context, dir string, h command, input map[string]any) error {
	ctx, cancel := context.WithTimeout(parent, h.Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := json.Marshal(input)
	if err != nil {
		return err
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
	cmd.Stdin = bytes.NewReader(append(data, '\n'))
	var out, diagnostic output
	cmd.Stdout = &out
	cmd.Stderr = &diagnostic
	release, err := winproc.StartTree(cmd)
	if err != nil {
		return err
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
		return ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() != 2 && !h.BlockOnFailure {
			return nil
		}
		msg := strings.TrimSpace(diagnostic.buf.String())
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	if out.overflow {
		return errors.New("hook output exceeds 32 KiB")
	}
	if len(bytes.TrimSpace(out.buf.Bytes())) == 0 {
		return nil
	}
	var decision struct {
		Continue                     *bool
		Decision, Reason, StopReason string
		HookSpecificOutput           struct{ HookEventName, PermissionDecision, PermissionDecisionReason string }
	}
	raw := bytes.TrimSpace(out.buf.Bytes())
	if raw[0] != '{' {
		return nil
	}
	if err = json.Unmarshal(raw, &decision); err != nil {
		return fmt.Errorf("invalid hook output: %w", err)
	}
	if decision.HookSpecificOutput.HookEventName != "" && decision.HookSpecificOutput.HookEventName != h.Event {
		return errors.New("hook output names a different event")
	}
	if decision.Decision == "block" || decision.Decision == "deny" || decision.HookSpecificOutput.PermissionDecision == "deny" || (decision.Continue != nil && !*decision.Continue) {
		for _, msg := range []string{decision.HookSpecificOutput.PermissionDecisionReason, decision.Reason, decision.StopReason} {
			if msg != "" {
				return errors.New(msg)
			}
		}
		return errors.New("blocked by hook")
	}
	return nil
}
