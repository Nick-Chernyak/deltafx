package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"deltafx/internal/mods"
	"deltafx/internal/providers"
)

// The selected profile is captured with the worker journal. A resumed worker
// keeps its original tools and instructions; changing a mod affects new workers.
type workerProfile struct {
	Parent                                             *workerProfile `json:"parent,omitempty"`
	Name, Source, Description, Provider, Model, Effort string
	Tools                                              []string `json:"tools"`
	Servers                                            []string `json:"mcp_servers"`
	PromptMode                                         string   `json:"prompt"`
	Text                                               string   `json:"text,omitempty"`
}

func accepts(entries []string, name string) bool {
	return entries == nil || (!slices.Contains(entries, "!"+name) && (slices.Contains(entries, "*") || slices.Contains(entries, name)))
}

func (c *Client) allowsWorkerTool(name string) bool {
	if name == "show_document" {
		return c.canShowDocument()
	}
	if c.j.ParentID == "" {
		return true
	}
	if name == "subagent" && (c.owner == nil || c.owner.owner != nil) {
		return false
	}
	return c.j.WorkerProfile.allows(name)
}

func inheritWorkerProfile(p, parent *workerProfile) *workerProfile {
	if parent == nil {
		return p
	}
	if p == nil {
		p = &workerProfile{}
	}
	p.Parent = parent
	return p
}

func (p *workerProfile) allowsServer(server string) bool {
	if p == nil {
		return true
	}
	if !p.Parent.allowsServer(server) || !accepts(p.Servers, server) {
		return false
	}
	if p.allows("mcp_select_tool") {
		return true
	}
	for _, tool := range p.Tools {
		if strings.HasPrefix(tool, "mcp__"+server+"__") {
			return true
		}
	}
	return false
}

// Check the catalog's actual server name. A provider-compatible tool alias
// may have normalized punctuation or a shortened prefix.
func (p *workerProfile) allowsMCP(server, name string) bool {
	if p == nil {
		return true
	}
	return p.Parent.allowsMCP(server, name) && accepts(p.Servers, server) &&
		!slices.Contains(p.Tools, "!"+name) && (accepts(p.Tools, name) || p.allows("mcp_select_tool"))
}

func (p *workerProfile) allows(name string) bool {
	if strings.HasPrefix(name, "mcp__") {
		server, _, ok := strings.Cut(strings.TrimPrefix(name, "mcp__"), "__")
		return ok && p.allowsMCP(server, name)
	}
	if p != nil && !p.Parent.allows(name) {
		return false
	}
	switch name {
	case "list_files":
		name = "glob_files"
	case "run_command":
		name = "shell"
	case "skill_search":
		name = "capability_search"
	}
	if p == nil {
		return true
	}
	if name == "toolbox" && !slices.Contains(p.Tools, "!toolbox") {
		for _, hidden := range []string{"skill", "capability_search", "mcp_select_tool", "vision", "read_tool_result", "install_skill"} {
			if accepts(p.Tools, hidden) {
				return true
			}
		}
	}
	if (name == "skill" || name == "capability_search" || name == "mcp_select_tool") && !slices.Contains(p.Tools, "!"+name) && accepts(p.Tools, "toolbox") {
		return true
	}
	return accepts(p.Tools, name)
}

func (c *Client) workerPrompt(base string) string {
	if p := c.j.WorkerProfile; p != nil && p.Text != "" {
		if p.PromptMode == "replace" {
			base = p.Text + "\nFor questions about Δf or FX, use local help and source."
		} else {
			base += "\n" + p.Text
		}
	}
	if c.j.AgentInstructions != "" {
		base += "\nInstructions for this assignment:\n" + c.j.AgentInstructions
	}
	return base
}

type profileFolder struct{ root, dir, source string }

func profileFolders(workspace string) ([]profileFolder, error) {
	home, err := ProfileDir()
	if err != nil {
		return nil, err
	}
	dirs := []profileFolder{{home, "agents", "home"}}
	bundles, err := mods.Enabled()
	if err != nil {
		return nil, err
	}
	for _, b := range bundles {
		dirs = append(dirs, profileFolder{b.Root, "agents", "mod " + b.Name})
	}
	return append(dirs, profileFolder{workspace, ".fx/agents", "project"}), nil
}

func readProfileText(root *os.Root, path string, limit int64) (string, error) {
	f, err := root.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return "", errors.New("profile file exceeds its limit or is not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(b)) > limit || !utf8.Valid(b) {
		return "", errors.New("invalid or oversized profile file")
	}
	return string(b), nil
}

func loadWorkerProfile(workspace, name string) (*workerProfile, error) {
	if name == "" || name == "main" {
		return nil, nil
	}
	if !childName.MatchString(name) {
		return nil, errors.New("invalid profile name")
	}
	folders, err := profileFolders(workspace)
	if err != nil {
		return nil, err
	}
	return findWorkerProfile(folders, name)
}

func findWorkerProfile(folders []profileFolder, name string) (*workerProfile, error) {
	var fromMod *workerProfile
	for _, d := range folders {
		if d.source == "project" && fromMod != nil {
			return fromMod, nil
		}
		root, err := os.OpenRoot(d.root)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		dir := filepath.Join(d.dir, name)
		raw, err := readProfileText(root, filepath.Join(dir, "profile.json"), 64<<10)
		if errors.Is(err, os.ErrNotExist) {
			root.Close()
			continue
		}
		if err != nil {
			root.Close()
			return nil, err
		}
		var p workerProfile
		if err = json.Unmarshal([]byte(raw), &p); err != nil {
			root.Close()
			return nil, err
		}
		p.Text, err = readProfileText(root, filepath.Join(dir, "prompt.md"), 256<<10)
		root.Close()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		p.Name, p.Source, p.Parent = name, d.source, nil
		if p.Provider != "" && !providers.IsProviderRef(p.Provider) {
			return nil, fmt.Errorf("unknown provider %q in worker profile %s", p.Provider, name)
		}
		if strings.TrimSpace(p.Description) == "" || (p.PromptMode != "" && p.PromptMode != "append" && p.PromptMode != "replace") {
			return nil, fmt.Errorf("invalid description or prompt mode in profile %s", name)
		}
		if !strings.HasPrefix(d.source, "mod ") {
			return &p, nil
		}
		if fromMod != nil {
			return nil, fmt.Errorf("more than one enabled mod provides worker profile %q", name)
		}
		fromMod = &p
	}
	if fromMod != nil {
		return fromMod, nil
	}
	if name == "agent" {
		return nil, nil
	}
	return nil, fmt.Errorf("unknown worker profile %q", name)
}

func availableWorkerProfiles(workspace string) ([]workerProfile, error) {
	folders, err := profileFolders(workspace)
	if err != nil {
		return nil, err
	}
	choices := map[string]bool{"main": true, "agent": true}
	for _, d := range folders {
		root, err := os.OpenRoot(d.root)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		f, err := root.Open(d.dir)
		if err != nil {
			root.Close()
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		rows, err := f.ReadDir(-1)
		f.Close()
		root.Close()
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.IsDir() && childName.MatchString(row.Name()) {
				choices[row.Name()] = true
			}
		}
	}
	var names []string
	for name := range choices {
		names = append(names, name)
	}
	slices.Sort(names)
	var available []workerProfile
	for _, name := range names {
		if name == "main" {
			available = append(available, workerProfile{Name: "main", Source: "builtin"})
			continue
		}
		p, err := findWorkerProfile(folders, name)
		if err != nil {
			continue
		}
		if p == nil {
			p = &workerProfile{Name: name, Source: "builtin", Description: "A copy of the agent that starts it"}
		}
		available = append(available, *p)
	}
	return available, nil
}

func WorkerProfiles(workspace string) (string, error) {
	profiles, err := availableWorkerProfiles(workspace)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for _, p := range profiles {
		name := p.Name
		if p.Source == "builtin" {
			fmt.Fprintf(&out, "%s · inherit parent settings\n", name)
		} else if p.Provider != "" {
			fmt.Fprintf(&out, "%s · %s · %s · %s\n", name, p.Source, p.Provider, p.Description)
		} else {
			fmt.Fprintf(&out, "%s · %s · %s\n", name, p.Source, p.Description)
		}
	}
	return strings.TrimSpace(out.String()), nil
}

// Read the small parent header instead of loading attachments on every call.
// Check every parent link, including after a human approves a delayed request.
func (c *Client) workerAccess() string {
	if c.j.ParentID == "" {
		return c.j.Mode
	}
	parent, name, id := c.j.ParentID, c.j.AgentName, c.ID
	for depth := 0; depth < 4 && parent != ""; depth++ {
		dir, _, err := journalPaths(parent)
		if err != nil {
			return "read-only"
		}
		s, err := readSessionHeader(dir, parent)
		if err != nil || s.ID != parent || !strings.EqualFold(s.Workspace, c.j.Workspace) || s.Children[name] != id || (s.Mode != "ask" && s.Mode != "auto" && s.Mode != "always") {
			return "read-only"
		}
		if s.ParentID == "" {
			return s.Mode
		}
		parent, id, name = s.ParentID, parent, s.AgentName
	}
	return "read-only"
}

func admissionModeChanged(admitted, current string) bool {
	return (admitted == "auto" || admitted == "always") && current != admitted && current != "always"
}
