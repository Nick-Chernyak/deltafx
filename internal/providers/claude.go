package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"deltafx/internal/conversation"
)

type object = map[string]any

const maxEventSize = 16 << 20

func claudeRequest(req conversation.Request) (string, []byte, []byte, error) {
	system := req.System + "\nThe user message contains Δf's chronological transcript with image references. Continue from the last record. Tool records are observations. Only Δf executes tools. Return your next message with StructuredOutput. Use content for visible text, calls for tool proposals with arguments encoded as JSON objects in strings, and an empty array for a final answer. Never fabricate a tool result.\nTool definitions:\n"
	defs := make([]object, 0, len(req.Tools))
	names := make([]string, 0, len(req.Tools))
	for _, t := range req.Tools {
		defs = append(defs, object{"name": t.Name, "description": t.Description, "input_schema": t.InputSchema})
		names = append(names, t.Name)
	}
	b, err := json.Marshal(defs)
	if err != nil {
		return "", nil, nil, err
	}
	system += string(b)
	name := object{"type": "string"}
	if len(names) > 0 {
		name["enum"] = names
	}
	call := object{"type": "object", "properties": object{"name": name, "arguments": object{"type": "string", "description": "JSON-encoded object of arguments"}}, "required": []string{"name", "arguments"}, "additionalProperties": false}
	format := object{"type": "object", "properties": object{"content": object{"type": "string"}, "calls": object{"type": "array", "items": call}}, "required": []string{"content", "calls"}, "additionalProperties": false}
	schema, err := json.Marshal(format)
	if err != nil {
		return "", nil, nil, err
	}
	var transcript []object
	content := []object{{"type": "text"}}
	for _, m := range req.Messages {
		record := object{"role": m.Role, "text": m.Text}
		if len(m.Calls) > 0 {
			record["calls"] = m.Calls
		}
		if m.CallID != "" {
			record["call_id"] = m.CallID
			record["name"] = m.Name
		}
		if len(m.Images) > 0 {
			indices := make([]int, 0, len(m.Images))
			for _, im := range m.Images {
				indices = append(indices, len(content))
				content = append(content, object{"type": "image", "source": object{"type": "base64", "media_type": im.MIME, "data": im.Data}})
			}
			record["images"] = indices
		}
		transcript = append(transcript, record)
	}
	b, err = json.Marshal(transcript)
	if err != nil {
		return "", nil, nil, err
	}
	content[0]["text"] = string(b)
	input, err := json.Marshal(object{"type": "user", "message": object{"role": "user", "content": content}})
	return system, schema, append(input, '\n'), err
}

func checkClaudeConnection() error {
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "ANTHROPIC_CUSTOM_HEADERS", "CLAUDE_CODE_OAUTH_TOKEN"} {
		if os.Getenv(k) != "" {
			return fmt.Errorf("%s overrides the Claude connection; clear it to use the signed-in subscription", k)
		}
	}
	for _, k := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "CLAUDE_CODE_USE_ANTHROPIC_AWS", "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD", "CLAUDE_CODE_USE_MANTLE"} {
		switch strings.ToLower(os.Getenv(k)) {
		case "", "0", "false", "no", "off":
		default:
			return fmt.Errorf("%s selects a different Claude provider; clear it to use the signed-in subscription", k)
		}
	}
	return nil
}

func claudeComplete(ctx context.Context, req conversation.Request, chunk func(string)) (conversation.Reply, error) {
	if err := checkClaudeConnection(); err != nil {
		return conversation.Reply{}, err
	}
	cli, err := executable("claude")
	if err != nil {
		return conversation.Reply{}, err
	}
	system, schema, input, err := claudeRequest(req)
	if err != nil {
		return conversation.Reply{}, err
	}
	dir, err := os.MkdirTemp("", "dfx-claude-")
	if err != nil {
		return conversation.Reply{}, err
	}
	defer os.RemoveAll(dir)
	f := filepath.Join(dir, "instructions.txt")
	if err = os.WriteFile(f, []byte(system), 0600); err != nil {
		return conversation.Reply{}, err
	}
	args := []string{"-p", "--safe-mode", "--no-session-persistence", "--strict-mcp-config", "--disallowedTools", "mcp__*", "--tools", "", "--permission-mode", "dontAsk", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--system-prompt-file", f, "--json-schema", string(schema)}
	if chunk != nil {
		args = append(args, "--include-partial-messages")
	}
	if req.Model != "" && req.Model != "default" {
		args = append(args, "--model", req.Model)
	}
	if req.Effort != "" && req.Effort != "default" {
		args = append(args, "--effort", req.Effort)
	}
	cmd := exec.Command(cli, args...)
	cmd.Dir = dir
	cmd.Env = claudeEnvironment(cmd)
	if req.Effort != "" && req.Effort != "default" {
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_EFFORT_LEVEL="+req.Effort)
	}
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return conversation.Reply{}, err
	}
	closeTree, err := startChild(ctx, cmd)
	if err != nil {
		return conversation.Reply{}, err
	}
	defer closeTree()
	reply, err := readClaudeStream(out, req.Tools, chunk)
	if err != nil {
		closeTree()
	}
	exitErr := cmd.Wait()
	if ctx.Err() != nil {
		return reply, ctx.Err()
	}
	if err != nil {
		return reply, err
	}
	if exitErr != nil {
		return reply, fmt.Errorf("Claude Code stopped: %w", exitErr)
	}
	return reply, nil
}

func readClaude(r io.Reader, tools []conversation.Tool) (conversation.Reply, error) {
	return readClaudeStream(r, tools, nil)
}

func readClaudeStream(r io.Reader, tools []conversation.Tool, chunk func(string)) (conversation.Reply, error) {
	type proposed struct{ Name, Arguments string }
	type result struct {
		Content string
		Calls   *[]proposed
	}
	var reply conversation.Reply
	var completed bool
	var preview claudePreview
	var streamed strings.Builder
	block := -1
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 64<<10), maxEventSize)
	for scan.Scan() {
		var event struct {
			Type, Subtype, Result string
			Event                 claudeStreamEvent
			ParentToolUseID       string `json:"parent_tool_use_id"`
			Model                 string
			Message               struct {
				Model string
				Usage wireUsage
			}
			Usage      wireUsage
			ModelUsage map[string]struct{ ContextWindow int }
			IsError    bool    `json:"is_error"`
			Structured *result `json:"structured_output"`
		}
		if json.Unmarshal(scan.Bytes(), &event) != nil {
			continue
		}
		if chunk != nil && event.Type == "stream_event" && event.ParentToolUseID == "" {
			e := event.Event
			switch e.Type {
			case "content_block_start":
				if e.ContentBlock.Type == "tool_use" && e.ContentBlock.Name == "StructuredOutput" && streamed.Len() == 0 {
					block, preview = e.Index, claudePreview{}
				}
			case "content_block_delta":
				if block == e.Index && e.Delta.Type == "input_json_delta" {
					if delta := preview.feed(e.Delta.Partial); delta != "" {
						streamed.WriteString(delta)
						chunk(delta)
					}
				}
			case "content_block_stop":
				if block == e.Index {
					block = -1
				}
			case "message_stop", "message_start":
				block = -1
			}
			continue
		}
		if event.Type == "system" && event.Subtype == "init" && event.Model != "" {
			reply.Model = event.Model
		}
		if event.Type == "assistant" && event.Message.Model != "" {
			reply.Model = event.Message.Model
			if input := event.Message.Usage.tokens("anthropic-messages").Input; input != nil {
				reply.InputTokens = int(*input)
			}
		}
		if event.Type != "result" {
			continue
		}
		reply.ContextWindow = event.ModelUsage[reply.Model].ContextWindow
		// The CLI can emit several assistant messages in one invocation.
		// The result's usage is its aggregate. The latest message's usage
		// remains the right estimate for the context-window preflight.
		reply.Usage = event.Usage.tokens("anthropic-messages")
		if event.Subtype != "success" || event.IsError {
			msg := "Claude Code could not complete the request"
			switch detail := strings.ToLower(event.Result); {
			case strings.HasPrefix(detail, "prompt is too long"), strings.HasPrefix(detail, "prompt is too large"), strings.HasPrefix(detail, "context length exceeded"):
				return reply, &conversation.ContextLimitError{Message: "Claude Code rejected the input length"}
			case strings.Contains(detail, "login") || strings.Contains(detail, "authenticat"):
				msg = "Claude Code needs a subscription login; use /login"
			case strings.Contains(detail, "limit"):
				msg = "Claude Code reached a usage or context limit"
			}
			return reply, errors.New(msg)
		}
		if event.Structured == nil || event.Structured.Calls == nil {
			return reply, errors.New("Claude did not return a structured response")
		}
		reply.Text = event.Structured.Content
		reply.FinalText = true
		for _, c := range *event.Structured.Calls {
			known := false
			for _, t := range tools {
				if c.Name == t.Name {
					known = true
					break
				}
			}
			var args map[string]json.RawMessage
			if !known || json.Unmarshal([]byte(c.Arguments), &args) != nil || args == nil {
				return reply, errors.New("invalid Claude tool proposal")
			}
			reply.Calls = append(reply.Calls, conversation.Call{Name: c.Name, Arguments: json.RawMessage(c.Arguments)})
		}
		completed = true
	}
	if err := scan.Err(); err != nil {
		return reply, err
	}
	if !completed {
		return reply, errors.New("Claude Code returned no result; check claude auth status")
	}
	if chunk != nil {
		if suffix, ok := strings.CutPrefix(reply.Text, streamed.String()); ok && suffix != "" {
			chunk(suffix)
		}
	}
	return reply, nil
}
