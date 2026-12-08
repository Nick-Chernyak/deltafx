package engine

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
)

func workerPurpose(texts ...string) string {
	for _, text := range texts {
		for _, part := range strings.FieldsFunc(text, unicode.IsControl) {
			if s := strings.TrimSpace(part); s != "" {
				if len(s) <= 100 {
					return s
				}
				return clampText(s, 100-len("…"))
			}
		}
	}
	return ""
}

// Capture the model-facing profile list and this owner's team once per turn.
// Actual start, status and report results describe later changes.
func (c *Client) workerGuidance() string {
	var out strings.Builder
	profiles, err := availableWorkerProfiles(c.j.Workspace)
	if err == nil {
		out.WriteString("\n\nAgent profiles for new subagents. Choose a profile only when the task needs it. Without one the child starts in main and inherits the parent's settings.")
		for _, p := range profiles {
			if p.Name == "main" {
				continue
			}
			fmt.Fprintf(&out, "\n- %s", p.Name)
			if p.Provider != "" {
				fmt.Fprintf(&out, " [%s]", p.Provider)
			}
			switch {
			case p.Source == "project":
				out.WriteString(" (from this repository)")
			case strings.HasPrefix(p.Source, "mod "):
				fmt.Fprintf(&out, " (from %s)", p.Source)
			}
			description := strings.Map(func(r rune) rune {
				if unicode.IsControl(r) {
					return ' '
				}
				return r
			}, clampText(p.Description, 160))
			fmt.Fprintf(&out, ": %s", description)
		}
	}
	c.children.mu.Lock()
	defer c.children.mu.Unlock()
	names := slices.Sorted(maps.Keys(c.children.workers))
	if len(names) == 0 {
		return out.String()
	}
	out.WriteString("\n\nYour subagents when this turn started:")
	for _, name := range names[:min(len(names), 20)] {
		w := c.children.workers[name]
		status := w.status
		switch status {
		case "done", "failed", "stopped", "interrupted":
			status = "idle, last work " + status
		}
		fmt.Fprintf(&out, "\n- %s: %s", name, status)
		if w.purpose != "" {
			fmt.Fprintf(&out, ". For: %s", w.purpose)
		}
	}
	if len(names) > 20 {
		fmt.Fprintf(&out, "\n- and %d more. Use status to list them all.", len(names)-20)
	}
	out.WriteString("\nKeep a worker while related tasks may follow. Close one when its context is no longer needed.")
	return out.String()
}
