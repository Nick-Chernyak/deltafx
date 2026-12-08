package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"deltafx/internal/conversation"
	"deltafx/internal/help"
)

func helpGuidance(tool string) string {
	return "\nYou are running inside dfx, which provides permission modes, worker profiles and /dx branches. For “what can you do?” or dfx setup, use " + tool +
		" (omit topic for this chat's live capabilities). For requested changes, read the relevant recipe and carry out the authorized steps."
}

func (c *Client) readHelp(args json.RawMessage, tools []conversation.Tool, catalog *mcpToolbox) (string, error) {
	var a struct{ Topic string }
	if err := json.Unmarshal(args, &a); err != nil {
		return "", err
	}
	switch strings.TrimPrefix(strings.ToLower(strings.TrimSpace(a.Topic)), "/") {
	case "", "capabilities", "overview", "features":
	default:
		return help.Read(a.Topic)
	}
	overview, err := help.Read("capabilities")
	if err != nil {
		return "", err
	}
	mode := c.workerAccess()
	var b strings.Builder
	runtime := "dfx Go agent loop"
	native := c.native
	if native != nil {
		runtime = "native Claude Code"
	}
	fmt.Fprintf(&b, "# This chat\n\nProvider: %s\nRuntime: %s\nPermission mode: %s\n", c.j.Provider, runtime, mode)
	if c.j.ParentID == "" {
		b.WriteString("Role: main chat\n")
	} else {
		profile := "main"
		if p := c.j.WorkerProfile; p != nil && p.Name != "" {
			profile = p.Name
		}
		fmt.Fprintf(&b, "Role: worker %s (profile %s). File tools are scoped to the parent project.\n", c.j.AgentName, profile)
	}
	if native != nil {
		var names []string
		for _, spec := range nativeToolPolicy {
			if !c.allowsNativeTool(spec.native, spec.dfx) || native.reportedTools != nil && !slices.Contains(native.reportedTools, spec.native) {
				continue
			}
			if native.tools.plan && (spec.native == "Edit" || spec.native == "Write") {
				continue
			}
			names = append(names, spec.native)
		}
		fmt.Fprintf(&b, "Claude plan mode: %t\n", native.tools.plan)
		label := "Claude tools reported for this session"
		if native.reportedTools == nil {
			label = "Claude tools allowed by dfx (availability depends on Claude and its plugins)"
		}
		writeHelpNames(&b, label, names)
	}
	var local, external []string
	for _, def := range tools {
		name := def.Name
		if !c.allowsWorkerTool(name) || mode == "read-only" && needsReview(name) || native != nil && !native.tools.permitsPlanCall(name) {
			continue
		}
		if strings.HasPrefix(name, "mcp__") {
			if native != nil {
				name = "mcp__dfx__" + name
			}
			external = append(external, name)
		} else {
			local = append(local, name)
		}
	}
	label := "dfx tools"
	if native != nil {
		label += " (Claude MCP prefix mcp__dfx__)"
	}
	writeHelpNames(&b, label, local)
	if len(external) > 0 {
		writeHelpNames(&b, "Registered external tools", external)
	}
	if catalog != nil && mode != "read-only" && slices.Contains(local, "toolbox") && len(catalog.servers) > 0 {
		writeHelpNames(&b, "MCP servers available through toolbox", slices.Clone(catalog.servers))
	}
	b.WriteString("\nTool calls follow the current permissions, hooks and provider rules. The general reference below also covers commands the user can run in the terminal.\n\n")
	return b.String() + overview, nil
}

// Bound inventories for installations with large MCP catalogs. Discovery tools
// remain available to look up individual schemas on demand.
func writeHelpNames(b *strings.Builder, label string, names []string) {
	slices.Sort(names)
	value := "none"
	if len(names) != 0 {
		value = strings.Join(names[:min(len(names), 32)], ", ")
		if len(names) > 32 {
			value += fmt.Sprintf(" (+%d more)", len(names)-32)
		}
	}
	fmt.Fprintf(b, "%s: %s\n", label, value)
}
