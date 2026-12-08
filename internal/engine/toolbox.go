package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"deltafx/internal/conversation"
	"deltafx/internal/hooks"
	"deltafx/internal/mcp"
	"deltafx/internal/skills"
)

func toolboxTool() conversation.Tool {
	return tool("toolbox", "Open, run, or search skills, MCP servers, and tools. Pass exactly one of open, run, or search. Open a server to list its tools, or search with server to find tools and their arguments. Use next_offset as offset for the next page. Use a tool's returned name and server to open its arguments or run it.", map[string]string{"open": "string", "kind": "string", "resource": "string", "offset": "integer", "run": "string", "arguments": "object", "search": "string", "server": "string", "limit": "integer"})
}

func installSkillTool() conversation.Tool {
	return tool("install_skill", "Install a skill from a local folder or Git repository when the user asks. Use skill to read an installed skill.", map[string]string{"source": "string", "skill": "string"}, "source")
}

type toolboxRequest struct {
	Open, Kind, Resource, Run, Server string
	Search                            *string
	Arguments                         json.RawMessage
	Offset, Limit                     int
}

// Resolve a toolbox call before checking permissions so that dispatch, approval
// labels, read-only mode and file undo all see the same effective operation.
func (c *Client) performTool(ctx context.Context, outer conversation.Call, known map[string]bool, tools []conversation.Tool) (output toolOutput, runErr error) {
	return c.performToolWithSteering(ctx, outer, known, tools, nil, nil, nil)
}

func (c *Client) performToolWithSteering(ctx context.Context, outer conversation.Call, known map[string]bool, tools []conversation.Tool, queue *SteeringQueue, scopes *scopedBatch, catalog *mcpToolbox) (output toolOutput, runErr error) {
	return c.prepareTool(ctx, outer, known, tools, queue, scopes, catalog, nil)
}

func (c *Client) prepareTool(ctx context.Context, outer conversation.Call, known map[string]bool, tools []conversation.Tool, queue *SteeringQueue, scopes *scopedBatch, catalog *mcpToolbox, job *toolJob) (output toolOutput, runErr error) {
	if _, pending := queue.peek(); pending {
		return toolOutput{}, errSteered
	}
	call := outer
	var inspect *toolboxRequest
	var server string
	if !c.allowsWorkerTool(call.Name) {
		return toolOutput{}, errors.New("tool unavailable to this worker")
	}
	if call.Name == "toolbox" && known["toolbox"] {
		var r toolboxRequest
		if err := json.Unmarshal(call.Arguments, &r); err != nil {
			return toolOutput{}, err
		}
		fields := 0
		if r.Open != "" {
			fields++
		}
		if r.Run != "" {
			fields++
		}
		if r.Search != nil {
			fields++
		}
		if fields != 1 {
			return toolOutput{}, errors.New("pass exactly one of open, run or search")
		}
		if r.Run == "" {
			tools = append([]conversation.Tool(nil), tools...)
			if !known["read_tool_result"] {
				tools = append(tools, recallTool())
			}
			if c.workerAccess() != "read-only" {
				tools = append(tools, installSkillTool(), visionTool())
			}
			visible := tools[:0]
			for _, t := range tools {
				if c.allowsWorkerTool(t.Name) {
					visible = append(visible, t)
				}
			}
			tools = visible
			inspect = &r
		} else if r.Run == "toolbox" {
			return toolOutput{}, errors.New("toolbox cannot call itself")
		} else {
			server = r.Server
			call.Name = r.Run
			call.Arguments = r.Arguments
			if len(call.Arguments) == 0 {
				call.Arguments = json.RawMessage("{}")
			}
		}
	}
	// Scoped MCP lookup below checks the actual server from the catalog.
	lazyMCP := catalog != nil && !known[call.Name] && strings.HasPrefix(call.Name, "mcp__")
	if !lazyMCP && !c.allowsWorkerTool(call.Name) {
		return toolOutput{}, errors.New("tool unavailable to this worker")
	}
	if c.workerAccess() == "read-only" && needsReview(call.Name) {
		return toolOutput{}, errors.New("blocked by read-only mode")
	}
	installSkill := call.Name == "install_skill" && (known["install_skill"] || outer.Name == "toolbox" && known["toolbox"])
	extra := outer.Name == "toolbox" && known["toolbox"] && (call.Name == "vision" || call.Name == "read_tool_result")
	var selected *mcp.Tool
	reviewSchema := c.lookupTool(tools, call.Name)
	if lazyMCP {
		if outer.Name != "toolbox" || !known["toolbox"] {
			return toolOutput{}, errors.New("use toolbox run for MCP tools")
		}
		if server == "" {
			server = catalog.serverFor(call.Name)
		}
		lookupCtx, end := queue.interruptible(ctx)
		def, err := catalog.resolve(lookupCtx, c, call.Name, server)
		if end() && ctx.Err() == nil {
			return toolOutput{}, errSteered
		}
		if err != nil {
			return toolOutput{}, err
		}
		// Pass the exact schema through the usual admission path for this call.
		// Future model requests continue to advertise only the toolbox.
		selected = &def
		schema := mcpDefinition(def)
		reviewSchema = &schema
	} else if catalog != nil && known[call.Name] {
		if def, ok := catalog.direct[call.Name]; ok {
			server, selected = def.Server, &def
		}
	}
	if !known[call.Name] && selected == nil && !installSkill && !extra {
		return toolOutput{}, errors.New("unknown tool")
	}
	hookInput := map[string]any{"tool_name": call.Name, "tool_use_id": call.ID, "tool_input": call.Arguments}
	pre, err := c.dispatchHook(ctx, "PreToolUse", hookInput)
	if err != nil {
		return toolOutput{}, err
	}
	if err = pre.Blocked(); err != nil {
		return toolOutput{stop: pre.Stop}, err
	}
	if pre.Input != nil {
		call.Arguments = pre.Input
		hookInput["tool_input"] = pre.Input
		if inspect != nil {
			var revised toolboxRequest
			if err := json.Unmarshal(call.Arguments, &revised); err != nil {
				return toolOutput{}, err
			}
			if revised.Run != "" || ((revised.Open == "") == (revised.Search == nil)) {
				return toolOutput{}, errors.New("toolbox inspection must still open or search after a hook rewrite")
			}
			inspect = &revised
		}
	}
	preNote := hookNote("PreToolUse", call.Name, pre.Context)
	defer func() {
		if output.deferred {
			return
		}
		if job != nil && job.run != nil {
			job.after = func() { c.afterTool(ctx, hookInput, preNote, &job.output, &job.err) }
			return
		}
		c.afterTool(ctx, hookInput, preNote, &output, &runErr)
	}()
	dir, scoped, outside, err := toolLocation(c.j.Workspace, call)
	if err != nil {
		return toolOutput{}, err
	}
	if outside && !c.ownsLocalFiles() {
		return toolOutput{}, errors.New("external paths are unavailable to a scoped worker")
	}
	externalRead := outside && !needsReview(call.Name)
	if needsReview(call.Name) {
		call = scoped // Review and execute the same expanded file path or shell cwd.
	}
	if !outside && scopes != nil {
		hold, err := scopes.visit(ctx, c, scoped)
		if err != nil {
			return toolOutput{}, err
		}
		if hold {
			return toolOutput{deferred: true, text: scopedCallDeferred}, nil
		}
	}
	var admittedMode string
	if needsReview(call.Name) || outside || pre.Decision == hooks.Ask {
		mandatory := outside || call.Name == "web_search" || strings.HasPrefix(call.Name, "mcp__")
		admission := callAdmission{outside: externalRead, schema: reviewSchema, rewritten: pre.Input}
		defer func() {
			if !output.deferred {
				output.review = admission.review
			}
		}()
		reviewCtx, endReview := queue.interruptible(ctx)
		err := c.approveTool(reviewCtx, call, pre.Decision, mandatory, &admission)
		if endReview() && ctx.Err() == nil {
			return toolOutput{}, errSteered
		}
		if err != nil {
			return toolOutput{}, err
		}
		admittedMode = admission.mode
		if admission.file != nil {
			ctx = context.WithValue(ctx, fileGrantKey{}, admission.file)
		}
		// A symlink or rule can change during an interactive approval.
		if !outside && scopes != nil {
			hold, err := scopes.visit(ctx, c, scoped)
			if err != nil {
				return toolOutput{}, err
			}
			if hold {
				return toolOutput{deferred: true, text: scopedCallDeferred}, nil
			}
		}
	}
	if ctx.Err() != nil {
		return toolOutput{}, ctx.Err()
	}
	if _, pending := queue.peek(); pending {
		return toolOutput{}, errSteered
	}
	checkAccess := func() error {
		mode := c.workerAccess()
		if needsReview(call.Name) && mode == "read-only" || admissionModeChanged(admittedMode, mode) {
			return errors.New("worker permission changed to " + mode + "; request again")
		}
		return nil
	}
	if err := checkAccess(); err != nil {
		return toolOutput{}, err
	}
	if job != nil {
		if call.Name == "subagent" {
			a, err := decodeWorkerRequest(call.Arguments)
			if err != nil {
				return toolOutput{}, err
			}
			if a.Action == "wait" {
				job.run, err = c.agentWaitResult(a.Agent, queue)
				return toolOutput{}, err
			}
			return textOutput(c.runSubagent(ctx, call, queue))
		}
		if !parallelRead(call.Name) {
			return toolOutput{}, errors.New("tool is not eligible for parallel reading")
		}
		job.run = func(runCtx context.Context) (toolOutput, error) {
			if err := checkAccess(); err != nil {
				return toolOutput{}, err
			}
			switch call.Name {
			case "web_fetch":
				return textOutput(c.fetch(runCtx, call.Arguments))
			case "web_search":
				text, report, err := searchWeb(runCtx, c.j.Provider, c.j.Model, call.Arguments)
				if report != nil {
					job.saveUsage = func() error {
						return c.recordUsage("web_search", modelOutcome(err), conversation.Request{Provider: c.j.Provider, Model: c.j.Model}, *report)
					}
				}
				return textOutput(text, err)
			case "read_tool_result":
				return textOutput(c.j.recall(call.Arguments))
			default:
				return readFromWorkspace(runCtx, dir, scoped, known)
			}
		}
		return toolOutput{}, nil
	}
	if inspect != nil {
		lookupCtx, end := queue.interruptible(ctx)
		page, err := c.inspectToolbox(lookupCtx, *inspect, tools, catalog)
		if end() && ctx.Err() == nil {
			return toolOutput{}, errSteered
		}
		return toolOutput{text: page, saveFull: true}, err
	}
	if selected != nil {
		result, err := mcp.CallOnServer(ctx, c.j.Workspace, server, *selected, call.Arguments)
		return toolOutput{text: result.Text, images: result.Images, saveFull: true}, err
	}
	if call.Name == "dfx_help" {
		return textOutput(c.readHelp(call.Arguments, tools, catalog))
	}
	if known[call.Name] && strings.HasPrefix(call.Name, "mcp__") {
		result, err := mcp.Call(ctx, c.j.Workspace, call.Name, call.Arguments)
		return toolOutput{text: result.Text, images: result.Images, saveFull: true}, err
	}
	if call.Name == "vision" {
		return textOutput(c.vision(ctx, call.Arguments))
	}
	if call.Name == "read_tool_result" {
		return textOutput(c.j.recall(call.Arguments))
	}
	if installSkill {
		var a struct{ Source, Skill string }
		if err := json.Unmarshal(call.Arguments, &a); err != nil {
			return toolOutput{}, err
		}
		cat, err := skills.ForWorkspace(c.j.Workspace)
		if err != nil {
			return toolOutput{}, err
		}
		source, filter := skills.ParseInstall(a.Source)
		if a.Skill != "" {
			filter = a.Skill
		}
		names, err := cat.Install(ctx, source, filter)
		return textOutput(strings.Join(names, ", "), err)
	}
	if externalRead || string(scoped.Arguments) != string(call.Arguments) || call.Name == "read_file" {
		return readFromWorkspace(ctx, dir, scoped, known)
	}
	return textOutput(c.executeCall(ctx, call, known, queue))
}

func readFromWorkspace(ctx context.Context, dir string, scoped conversation.Call, known map[string]bool) (toolOutput, error) {
	if scoped.Name == "read_file" {
		img, err := imageFile(dir, scoped.Arguments)
		if err != nil {
			return toolOutput{}, err
		}
		if img != nil {
			return imageOutput(img), nil
		}
	}
	return textOutput(execute(ctx, dir, scoped, known))
}

type toolboxItem struct {
	Name        string          `json:"name"`
	Kind        string          `json:"kind"`
	Server      string          `json:"server,omitempty"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"arguments,omitempty"`
}

func (c *Client) inspectToolbox(ctx context.Context, r toolboxRequest, tools []conversation.Tool, catalog *mcpToolbox) (string, error) {
	cat, err := skills.ForWorkspace(c.j.Workspace)
	if err != nil {
		return "", err
	}
	if r.Offset < 0 || r.Limit < 0 {
		return "", errors.New("offset and limit must be nonnegative")
	}
	limit := r.Limit
	if limit == 0 {
		limit = 20
	}
	limit = min(limit, 100)
	var found []toolboxItem
	var notices []string
	query := ""
	if r.Search != nil {
		query = strings.ToLower(strings.TrimSpace(*r.Search))
	}
	openServer := catalog != nil && (r.Kind == "" || r.Kind == "mcp_server") && slices.Contains(catalog.servers, r.Open)
	if catalog != nil {
		found, notices, err = catalog.items(ctx, c, r, query)
		if err != nil {
			return "", err
		}
	}
	for _, t := range tools {
		if r.Server != "" || (r.Kind != "" && r.Kind != "tool") {
			continue
		}
		if r.Open != "" && r.Open != t.Name {
			continue
		}
		if r.Search != nil && !strings.Contains(strings.ToLower(t.Name+" "+t.Description), query) {
			continue
		}
		found = append(found, toolboxItem{Name: t.Name, Kind: "tool", Description: t.Description, Schema: t.InputSchema})
	}
	if r.Server == "" && (r.Kind == "" || r.Kind == "skill") && ((r.Open != "" && c.allowsWorkerTool("skill")) || (r.Search != nil && c.allowsWorkerTool("skill_search"))) {
		if r.Open != "" {
			matches, err := cat.Search(r.Open, 100)
			if err != nil {
				return "", err
			}
			for _, sk := range matches {
				if strings.EqualFold(sk.Name, r.Open) {
					if len(found) > 0 || openServer {
						return "", errors.New("name is ambiguous; specify kind")
					}
					resource, err := cat.Read(sk.Name, "", r.Resource, r.Offset)
					if err != nil {
						return "", err
					}
					b, err := json.Marshal(resource)
					return string(b), err
				}
			}
		} else {
			matches, err := cat.Search(query, 100)
			if err != nil {
				return "", err
			}
			for _, sk := range matches {
				found = append(found, toolboxItem{Name: sk.Name, Kind: "skill", Description: sk.Description})
			}
		}
	}
	if r.Open != "" && len(found) == 0 && !openServer {
		if len(notices) > 0 {
			return "", fmt.Errorf("no available tool, skill or server named %q (%s)", r.Open, strings.Join(notices, "; "))
		}
		return "", fmt.Errorf("no available tool, skill or server named %q", r.Open)
	}
	if r.Open != "" && !openServer && r.Server == "" {
		b, err := json.Marshal(found)
		return string(b), err
	}
	return renderToolboxPage(found, notices, r.Offset, limit, openServer || r.Search != nil)
}

func renderToolboxPage(found []toolboxItem, notices []string, offset, limit int, listing bool) (string, error) {
	total := len(found)
	start := min(offset, total)
	rows := found[start : start+min(limit, total-start)]
	if rows == nil {
		rows = []toolboxItem{}
	}
	page := struct {
		Items   []toolboxItem `json:"items"`
		Total   int           `json:"total_matches"`
		Next    *int          `json:"next_offset"`
		Notices []string      `json:"notices,omitempty"`
	}{Items: rows, Total: total, Notices: notices}
	for {
		end := start + len(page.Items)
		if end < total {
			page.Next = &end
		}
		b, err := json.Marshal(page)
		if err != nil {
			return "", err
		}
		// Keep the continuation offset in the inline result even when a
		// search finds many large schemas. Exact opens return the full schema.
		if len(b) > inlineToolResultBytes && len(page.Items) > 1 {
			page.Items = page.Items[:(len(page.Items)+1)/2]
			continue
		}
		if len(b) > inlineToolResultBytes && len(page.Items) == 1 && listing {
			row := page.Items[0]
			if row.Schema != nil || row.Description != "" {
				row.Schema, row.Description = nil, ""
				page.Items = []toolboxItem{row}
				continue
			}
		}
		return string(b), nil
	}
}
