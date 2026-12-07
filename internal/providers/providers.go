// Package providers offers stateless completions. File access, tool execution,
// permissions and persistent history belong to the Go harness.
package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"deltafx/internal/conversation"
)

var catalog = struct {
	sync.RWMutex
	models []string
}{}

func Models(provider string) []string {
	if provider == "claude" {
		return []string{"default", "sonnet", "opus", "haiku"}
	}
	catalog.RLock()
	defer catalog.RUnlock()
	return append([]string{"default"}, catalog.models...)
}

func Efforts(provider string) []string {
	if provider == "claude" {
		return []string{"default", "low", "medium", "high", "xhigh", "max"}
	}
	return []string{"default", "low", "medium", "high", "xhigh"}
}

func executable(provider string) (string, error) {
	// npm on Windows installs a command wrapper. Run its native binary directly,
	// so prompts, options and file paths never pass through cmd.exe.
	if provider == "codex" {
		if wrapper, err := exec.LookPath("codex.cmd"); err == nil {
			pattern := filepath.Join(filepath.Dir(wrapper), "node_modules", "@openai", "codex", "node_modules", "@openai", "codex-win32-*", "vendor", "*", "bin", "codex.exe")
			if matches, _ := filepath.Glob(pattern); len(matches) == 1 {
				return matches[0], nil
			}
		}
	}
	if p, err := exec.LookPath(provider + ".exe"); err == nil {
		return p, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".local", "bin", provider+".exe")
		if s, err := os.Stat(p); err == nil && s.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", fmt.Errorf("install the native %s CLI and sign in first", provider)
}

func Login(provider string) *exec.Cmd {
	if provider != "claude" && provider != "codex" {
		return nil
	}
	p, err := executable(provider)
	if err != nil {
		p = provider + ".exe"
	}
	if provider == "claude" {
		return exec.Command(p, "auth", "login", "--claudeai")
	}
	return exec.Command(p, "login")
}

func Complete(parent context.Context, req conversation.Request, chunk func(string)) (conversation.Reply, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	if req.Effort != "" && !slices.Contains(Efforts(req.Provider), req.Effort) {
		return conversation.Reply{}, errors.New("unsupported reasoning effort")
	}
	switch req.Provider {
	case "claude":
		return claudeComplete(ctx, req, chunk)
	case "codex":
		return codexComplete(ctx, req, chunk)
	default:
		return conversation.Reply{}, errors.New("unknown provider")
	}
}
