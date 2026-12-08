package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"deltafx/internal/conversation"
	"deltafx/internal/mcp"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

var errNativeToolStop = errors.New("a dfx hook stopped the Claude turn")

func toolResultMessage(call conversation.Call, output toolOutput, toolErr error, handle int) conversation.Message {
	result := output.text
	status := "finished"
	if output.deferred {
		status = "deferred"
	}
	if toolErr != nil {
		status = "failed"
		if errors.Is(toolErr, errSteered) {
			status = "cancelled"
		}
		if !errors.Is(toolErr, mcp.ErrToolFailure) || result == "" {
			result = strings.TrimSpace(result + "\n" + toolErr.Error())
		}
	}
	var saved string
	if len(result) > inlineToolResultBytes {
		switch {
		case !output.saveFull:
			saved = clampText(result, 256<<10)
		case len(result) > maxUndoFile:
			saved = clampText(result, maxUndoFile-len("…"))
		default:
			saved = result
		}
		result = clampText(result, inlineToolResultBytes) + fmt.Sprintf("\n[read_tool_result handle T%d]", handle)
	}
	return conversation.Message{Role: "tool", Name: call.Name, CallID: call.ID, Outcome: status, Review: output.review, Text: result, SavedOutput: saved, Images: output.images}
}

func nativeMCPResult(msg conversation.Message) *sdk.CallToolResult {
	r := &sdk.CallToolResult{IsError: msg.Outcome == "failed" || msg.Outcome == "cancelled"}
	r.Content = []sdk.Content{&sdk.TextContent{Text: carriedScopeText(msg)}}
	for _, img := range msg.Images {
		b, err := base64.StdEncoding.DecodeString(img.Data)
		if err != nil {
			return nativeToolError("Could not decode the saved tool image.")
		}
		r.Content = append(r.Content, &sdk.ImageContent{Data: b, MIMEType: img.MIME})
	}
	return r
}

// Tool use IDs belong to the Claude conversation. Transport request IDs change
// on reconnect. An incomplete intent cannot prove whether the action ran.
func (s *nativeTools) priorResult(call conversation.Call) *sdk.CallToolResult {
	var result *conversation.Message
	for i := len(s.client.j.Messages) - 1; i >= 0; i-- {
		msg := &s.client.j.Messages[i]
		if msg.Role == "tool" && msg.CallID == call.ID {
			result = msg
		}
		for _, prior := range msg.Calls {
			if prior.ID != call.ID {
				continue
			}
			if prior.Name != call.Name || !sameNativeArguments(prior.Arguments, call.Arguments) {
				return nativeToolError("Claude reused a tool-use ID for a different operation.")
			}
			if result == nil {
				return nativeToolError("The previous operation has an unknown outcome. Inspect the workspace before retrying.")
			}
			return nativeMCPResult(*result)
		}
	}
	if result != nil {
		return nativeToolError("The journal contains a tool result without its original request.")
	}
	return nil
}

func sameNativeArguments(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	decode := func(raw json.RawMessage) (any, error) {
		var v any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		err := d.Decode(&v)
		return v, err
	}
	x, err := decode(a)
	y, other := decode(b)
	return err == nil && other == nil && reflect.DeepEqual(x, y)
}

func (s *nativeTools) execute(ctx context.Context, req nativeToolRequest, queue *SteeringQueue) (err error) {
	call := req.call
	c := s.client
	if !s.known[call.Name] || !c.allowsWorkerTool(call.Name) {
		req.result <- nativeToolError("Tool unavailable in this chat.")
		return nil
	}
	if prior := s.priorResult(call); prior != nil {
		req.result <- prior
		return nil
	}
	if req.ctx.Err() != nil {
		req.result <- nativeToolError("Tool request cancelled before execution.")
		return nil
	}
	// Commit the intent before admission or side effects. A journal write
	// failure terminates the native turn, even when the network is still live.
	defer func() {
		if err != nil && !errors.Is(err, errNativeToolStop) {
			req.result <- nativeToolError("Could not persist the dfx tool operation. The turn has stopped.")
		}
	}()
	if err := c.add(conversation.Message{Role: "assistant", Calls: []conversation.Call{call}}); err != nil {
		return err
	}
	c.emit(toolStarted(call))
	callCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(req.ctx, cancel)
	defer func() { stop(); cancel() }()
	scopes := newScopedBatch(&c.j)
	var output toolOutput
	var toolErr error
	if s.plan && call.Name != "read_tool_result" && call.Name != "ask_user_question" && call.Name != "show_document" {
		toolErr = errors.New("tool blocked by Claude plan mode")
	} else if call.Name == "ask_user_question" || strings.HasPrefix(call.Name, "mcp__") {
		waitCtx, end := queue.interruptible(callCtx)
		output, toolErr = c.performToolWithSteering(waitCtx, call, s.known, s.tools, queue, scopes, &s.catalog)
		if end() && errors.Is(toolErr, context.Canceled) {
			toolErr = errSteered
		}
	} else {
		// Shell and worker waits use the steering queue to yield their live
		// session handles while the underlying command or worker continues.
		output, toolErr = c.performToolWithSteering(callCtx, call, s.known, s.tools, queue, scopes, &s.catalog)
	}
	hookCalls := []map[string]any{{"tool_name": call.Name, "tool_use_id": call.ID, "tool_input": call.Arguments}}
	batch, hookErr := c.dispatchHook(callCtx, "PostToolBatch", map[string]any{"tool_count": 1, "tool_calls": hookCalls})
	if hookErr != nil && callCtx.Err() == nil {
		c.emit(Event{Kind: "notice", Text: hookErr.Error()})
	}
	output.text = joinHookNotes(output.text, hookNote("PostToolBatch", "", batch.Context))
	msg := toolResultMessage(call, output, toolErr, len(c.j.Messages)+1)
	msg.ScopedRules = scopes.resultNotes()
	if err := c.add(msg); err != nil {
		return err
	}
	c.emit(Event{Kind: "tool", ToolID: call.ID, Text: msg.Text, Status: msg.Outcome})
	req.result <- nativeMCPResult(msg)
	if output.stop != "" || batch.Stop != "" {
		c.emit(Event{Kind: "notice", Text: "Hook stopped the turn: " + strings.TrimSpace(output.stop+" "+batch.Stop)})
		return errNativeToolStop
	}
	return nil
}
