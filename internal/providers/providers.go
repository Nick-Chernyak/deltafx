// Package providers connects the Go harness to model runtimes. Native Claude
// sessions use a persistent tool loop; other adapters expose completions.
package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"deltafx/internal/conversation"
)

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
	modelCache.Lock()
	for k := range modelCache.items {
		if k[0] == provider {
			delete(modelCache.items, k)
		}
	}
	modelCache.Unlock()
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
	switch req.Provider {
	case "claude":
		if req.Effort != "" && req.Effort != "default" {
			s, err := Discover(ctx, req.Provider, req.Model)
			if err != nil {
				return conversation.Reply{}, err
			}
			if err = s.Validate(req.Model, req.Effort); err != nil {
				return conversation.Reply{}, err
			}
		}
		return claudeComplete(ctx, req, chunk)
	case "codex":
		return codexComplete(ctx, req, chunk)
	default:
		if IsProviderRef(req.Provider) {
			return configuredComplete(ctx, req, chunk)
		}
		return conversation.Reply{}, errors.New("unknown provider")
	}
}
