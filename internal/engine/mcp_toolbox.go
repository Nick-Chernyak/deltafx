package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"deltafx/internal/conversation"
	"deltafx/internal/mcp"
)

// Each turn advertises server names. Catalogs and individual schemas enter
// the conversation only when a model asks for them through toolbox.
type mcpToolbox struct {
	servers []string
	origins map[string]string   // also resolves normalized or shortened names
	direct  map[string]mcp.Tool // selected definitions for profiles without toolbox
}

func (m *mcpToolbox) serverFor(name string) string {
	if server := m.origins[name]; server != "" {
		return server
	}
	var match string
	for _, server := range m.servers {
		if len(server) > len(match) && strings.HasPrefix(name, "mcp__"+server+"__") {
			match = server
		}
	}
	return match
}

func (m *mcpToolbox) load(ctx context.Context, c *Client, server string) (*mcp.Catalog, error) {
	if c.workerAccess() == "read-only" || !slices.Contains(m.servers, server) {
		return nil, fmt.Errorf("MCP server %q is unavailable", server)
	}
	return mcp.CatalogForServer(ctx, c.j.Workspace, server)
}

func mcpDefinition(t mcp.Tool) conversation.Tool {
	return conversation.Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema}
}

func (m *mcpToolbox) resolve(ctx context.Context, c *Client, name, server string) (mcp.Tool, error) {
	catalog, err := m.load(ctx, c, server)
	if err != nil {
		return mcp.Tool{}, err
	}
	for _, t := range catalog.Tools {
		if t.Name == name && c.j.WorkerProfile.allowsMCP(server, name) {
			return t, nil
		}
	}
	if catalog.LeftOut != nil {
		return mcp.Tool{}, fmt.Errorf("MCP tool %q is unavailable on %q (%s)", name, server, catalog.LeftOut)
	}
	return mcp.Tool{}, fmt.Errorf("MCP tool %q is unavailable on %q", name, server)
}

func (m *mcpToolbox) items(ctx context.Context, c *Client, r toolboxRequest, query string) ([]toolboxItem, []string, error) {
	if c.workerAccess() == "read-only" || r.Kind == "skill" {
		return nil, nil, nil
	}
	selected := r.Server
	if selected == "" && r.Open != "" {
		if slices.Contains(m.servers, r.Open) && r.Kind != "tool" {
			selected = r.Open
		} else if strings.HasPrefix(r.Open, "mcp__") && r.Kind != "mcp_server" {
			selected = m.serverFor(r.Open)
		}
	}
	servers := m.servers
	if selected != "" {
		servers = []string{selected}
	}
	var items []toolboxItem
	var notices []string
	for _, server := range servers {
		if r.Search != nil && selected == "" && r.Kind != "tool" && strings.Contains(strings.ToLower(server), query) {
			items = append(items, toolboxItem{Name: server, Kind: "mcp_server"})
		}
		if selected == "" && (query == "" || r.Kind == "mcp_server") {
			continue
		}
		catalog, err := m.load(ctx, c, server)
		if err != nil {
			if ctx.Err() != nil || selected != "" || errors.Is(err, mcp.ErrRequiredServer) {
				return nil, nil, err
			}
			notices = append(notices, fmt.Sprintf("%s: %v", server, err))
			continue
		}
		if catalog.LeftOut != nil {
			notices = append(notices, fmt.Sprintf("%s: %s", server, catalog.LeftOut))
		}
		for _, t := range catalog.Tools {
			if !c.j.WorkerProfile.allowsMCP(server, t.Name) || (r.Open != "" && r.Open != server && r.Open != t.Name) {
				continue
			}
			if query != "" && !strings.Contains(strings.ToLower(t.Name+" "+t.Description), query) {
				continue
			}
			if m.origins == nil {
				m.origins = make(map[string]string)
			}
			m.origins[t.Name] = server
			items = append(items, toolboxItem{Name: t.Name, Kind: "tool", Server: server, Description: t.Description, Schema: t.InputSchema})
		}
	}
	if r.Open != "" && r.Open == selected && r.Kind != "tool" {
		// FX opens a small server with arguments inline. For a larger catalog
		// open returns names, and a search or exact tool open returns schemas.
		withSchemas := false
		if len(items) <= 10 {
			b, err := json.Marshal(items)
			withSchemas = err == nil && len(b) <= 8<<10
		}
		if !withSchemas {
			for i := range items {
				items[i].Schema = nil
			}
		}
	}
	return items, notices, nil
}
