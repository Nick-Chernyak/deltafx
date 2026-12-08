// Package help serves the same offline reference to the CLI, TUI and model tools.
package help

import (
	"embed"
	"fmt"
	"strings"
)

//go:embed topics/*.md
var pages embed.FS

var topics = []struct{ name, description string }{
	{"capabilities", "What dfx can do and which tools the current chat can use"},
	{"dx", "Open a child chat, return to its parent and publish a report"},
	{"setup", "Install on another Windows PC and start a chat"},
	{"permissions", "Auto review, Ask, Read only, Always allow and saved approvals"},
	{"mods", "Build, install, update and move a local mod"},
	{"profiles", "Define an agent profile and delegate a task to it"},
	{"claude", "Native Claude Code, compaction, forks and usage"},
	{"extensions", "Skills, MCP servers, hooks and persona"},
}

func Read(topic string) (string, error) {
	topic = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(topic)), "/")
	switch topic {
	case "", "topics", "index", "help":
		var b strings.Builder
		b.WriteString("# dfx help\n\ndfx is a Windows coding terminal. The selected provider runs the model. dfx manages chats, permissions, PowerShell sessions, file undo and worker agents.\n\n")
		for _, t := range topics {
			fmt.Fprintf(&b, "  %-12s  %s\n", t.name, t.description)
		}
		b.WriteString("\nRead a topic with dfx help <topic> in PowerShell or /help <topic> in a chat. Use /help on its own to search slash commands.")
		return b.String(), nil
	case "install", "installation", "folder", "folders", "workspace", "workspaces":
		topic = "setup"
	case "overview", "features":
		topic = "capabilities"
	case "branch", "branches":
		topic = "dx"
	case "mode", "modes", "safety", "allowlist":
		topic = "permissions"
	case "mod":
		topic = "mods"
	case "agent", "agents", "profile", "agent profiles", "agents profiles", "agent-profiles", "subagent", "subagents":
		topic = "profiles"
	case "native":
		topic = "claude"
	case "skills", "mcp", "hooks", "persona":
		topic = "extensions"
	}
	for _, t := range topics {
		if t.name == topic {
			page, err := pages.ReadFile("topics/" + topic + ".md")
			return strings.TrimSpace(string(page)), err
		}
	}
	return "", fmt.Errorf("unknown dfx help topic %q. Use dfx help or /help topics to list topics", topic)
}
