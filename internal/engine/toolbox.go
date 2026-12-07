package engine

import (
	"context"
	"deltafx/internal/conversation"
	"deltafx/internal/hooks"
	"deltafx/internal/skills"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func toolboxTool() conversation.Tool {
	return tool("toolbox", "Open, run, or search the skills, MCP servers, and tools in the toolbox list. Pass exactly one of open, run, or search.", map[string]string{"open": "string", "kind": "string", "resource": "string", "offset": "integer", "run": "string", "arguments": "object", "search": "string", "server": "string", "limit": "integer"})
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
	return c.performToolWithSteering(ctx, outer, known, tools, nil, nil)
}

func (c *Client) performToolWithSteering(ctx context.Context, outer conversation.Call, known map[string]bool, tools []conversation.Tool, queue *SteeringQueue, scopes *scopedBatch) (output toolOutput, runErr error) {
	if _, pending := queue.peek(); pending {
		return toolOutput{}, errSteered
	}
	call := outer
	var inspect *toolboxRequest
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
			call.Name = r.Run
			call.Arguments = r.Arguments
			if len(call.Arguments) == 0 {
				call.Arguments = json.RawMessage("{}")
			}
		}
	}
	if !c.allowsWorkerTool(call.Name) {
		return toolOutput{}, errors.New("tool unavailable to this worker")
	}
	if c.workerAccess() == "read-only" && needsReview(call.Name) {
		return toolOutput{}, errors.New("blocked by read-only mode")
	}
	installSkill := outer.Name == "toolbox" && known["toolbox"] && call.Name == "install_skill"
	extra := outer.Name == "toolbox" && known["toolbox"] && (call.Name == "vision" || call.Name == "read_tool_result")
	if !known[call.Name] && !installSkill && !extra {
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
		if !output.deferred {
			c.afterTool(ctx, hookInput, preNote, &output, &runErr)
		}
	}()
	dir, scoped, outside, err := readLocation(c.j.Workspace, call)
	if err != nil {
		return toolOutput{}, err
	}
	if outside && (!c.interactive || c.j.ParentID != "") {
		return toolOutput{}, errors.New("external paths require interactive review in the parent chat")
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
	if needsReview(call.Name) || outside || pre.Decision == hooks.Ask {
		mandatory := outside || call.Name == "web_search" || strings.HasPrefix(call.Name, "mcp__")
		admission := callAdmission{outside: outside, schema: c.lookupTool(tools, call.Name), rewritten: pre.Input}
		initialMode := c.workerAccess()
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
		if initialMode == "auto" && c.workerAccess() != "auto" {
			return toolOutput{}, errors.New("worker permission changed to " + c.workerAccess() + " during admission; request again")
		}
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
	if needsReview(call.Name) && c.workerAccess() == "read-only" {
		return toolOutput{}, errors.New("worker permission changed to read-only")
	}
	if inspect != nil {
		return textOutput(c.inspectToolbox(*inspect, tools))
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
	if call.Name == "read_file" {
		img, err := imageFile(dir, scoped.Arguments)
		if err != nil {
			return toolOutput{}, err
		}
		if img != nil {
			return imageOutput(img), nil
		}
	}
	if outside || string(scoped.Arguments) != string(call.Arguments) {
		return textOutput(execute(ctx, dir, scoped, known))
	}
	return textOutput(c.executeCall(ctx, call, known))
}

func (c *Client) inspectToolbox(r toolboxRequest, tools []conversation.Tool) (string, error) {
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
	type item struct {
		Name        string          `json:"name"`
		Kind        string          `json:"kind"`
		Description string          `json:"description,omitempty"`
		Schema      json.RawMessage `json:"arguments,omitempty"`
	}
	var found []item
	query := ""
	if r.Search != nil {
		query = strings.ToLower(*r.Search)
	}
	for _, t := range tools {
		server := strings.HasPrefix(t.Name, "mcp__"+r.Server+"__")
		if r.Server != "" && !server {
			continue
		}
		if r.Open != "" && !(r.Open == t.Name && (r.Kind == "" || r.Kind == "tool")) && !((r.Kind == "" || r.Kind == "mcp_server") && strings.HasPrefix(t.Name, "mcp__"+r.Open+"__")) {
			continue
		}
		if r.Search != nil && !strings.Contains(strings.ToLower(t.Name+" "+t.Description), query) {
			continue
		}
		found = append(found, item{t.Name, "tool", t.Description, t.InputSchema})
	}
	if r.Server == "" && (r.Kind == "" || r.Kind == "skill") && ((r.Open != "" && c.allowsWorkerTool("skill")) || (r.Search != nil && c.allowsWorkerTool("skill_search"))) {
		if r.Open != "" {
			matches, err := cat.Search(r.Open, 100)
			if err != nil {
				return "", err
			}
			for _, sk := range matches {
				if strings.EqualFold(sk.Name, r.Open) {
					if len(found) > 0 {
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
			matches, err := cat.Search(query, limit)
			if err != nil {
				return "", err
			}
			for _, sk := range matches {
				found = append(found, item{sk.Name, "skill", sk.Description, nil})
			}
		}
	}
	if r.Open != "" && len(found) == 0 {
		return "", fmt.Errorf("no available tool, skill or server named %q", r.Open)
	}
	if len(found) > limit {
		found = found[:limit]
	}
	if found == nil {
		found = []item{}
	}
	b, err := json.Marshal(found)
	return string(b), err
}
