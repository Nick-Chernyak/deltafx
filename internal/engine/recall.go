package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"deltafx/internal/conversation"
)

func recallTool() conversation.Tool {
	return conversation.Tool{Name: "read_tool_result", Description: "Read more of a truncated tool result by its handle: pass query to find lines containing some text, or start_byte and byte_count for a byte range. To find earlier turns and tool calls after context compaction, pass search instead of a handle.", InputSchema: json.RawMessage(`{"type":"object","properties":{"handle":{"type":"string"},"query":{"type":"string"},"start_byte":{"type":"integer"},"byte_count":{"type":"integer"},"search":{"type":"array","items":{"type":"string"},"maxItems":3}},"additionalProperties":false}`)}
}

func (j *journal) recall(args json.RawMessage) (string, error) {
	var a struct {
		Handle, Query string
		Start         *int `json:"start_byte"`
		Count         *int `json:"byte_count"`
		Search        []string
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", err
	}
	if a.Search != nil {
		if a.Handle != "" || a.Query != "" || a.Start != nil || a.Count != nil || len(a.Search) < 1 || len(a.Search) > 3 {
			return "", errors.New("use one to three search phrases without a handle or range")
		}
		for i, q := range a.Search {
			a.Search[i] = strings.ToLower(strings.TrimSpace(q))
			if a.Search[i] == "" {
				return "", errors.New("empty search phrase")
			}
		}
		var hits []string
		for i, m := range j.Messages[:j.savedCheckpoint().Through] {
			if m.Recovery {
				continue
			}
			body := m.Text
			for _, call := range m.Calls {
				body += "\n" + call.Name + " " + string(call.Arguments)
			}
			for _, line := range strings.Split(body, "\n") {
				lower := strings.ToLower(line)
				for _, q := range a.Search {
					if strings.Contains(lower, q) {
						hits = append(hits, fmt.Sprintf("T%d %s · %s", i+1, m.Role, clampText(line, 400)))
						break
					}
				}
				if len(hits) >= 30 {
					break
				}
			}
			if len(hits) >= 30 {
				break
			}
		}
		if len(hits) == 0 {
			return "No matching saved records.", nil
		}
		return strings.Join(hits, "\n"), nil
	}
	index, err := strconv.Atoi(strings.TrimPrefix(a.Handle, "T"))
	if err != nil || index < 1 || index > len(j.Messages) || a.Handle != "T"+strconv.Itoa(index) {
		return "", errors.New("choose a saved record handle such as T12")
	}
	m := j.Messages[index-1]
	if m.Recovery || (m.Role != "tool" && index > j.savedCheckpoint().Through) {
		return "", errors.New("record unavailable")
	}
	body := m.Text
	if m.SavedOutput != "" {
		body = m.SavedOutput
	}
	for _, call := range m.Calls {
		body += "\n" + call.Name + " " + string(call.Arguments)
	}
	if a.Query != "" {
		if a.Start != nil || a.Count != nil {
			return "", errors.New("choose query or a byte range")
		}
		var lines []string
		for _, l := range strings.Split(body, "\n") {
			if strings.Contains(strings.ToLower(l), strings.ToLower(a.Query)) {
				lines = append(lines, clampText(l, 2048))
				if len(lines) >= 20 {
					break
				}
			}
		}
		if len(lines) == 0 {
			return "No matching lines.", nil
		}
		return clampText(strings.Join(lines, "\n"), 16<<10), nil
	}
	start, count := 1, 8192
	if a.Start != nil {
		start = *a.Start
	}
	if a.Count != nil {
		count = *a.Count
	}
	if start < 1 || start-1 > len(body) || count < 1 || count > 32768 {
		return "", errors.New("choose a valid first byte and a byte_count from 1 to 32768")
	}
	off := start - 1
	if off < len(body) && !utf8.RuneStart(body[off]) {
		return "", errors.New("start_byte splits a UTF-8 character")
	}
	end := off + min(count, len(body)-off)
	for end > off && end < len(body) && !utf8.RuneStart(body[end]) {
		end--
	}
	chunk := body[off:end]
	if end < len(body) {
		if end == off {
			return "", errors.New("byte_count is too small for the first character")
		}
		chunk += fmt.Sprintf("\n[continue %s at start_byte %d]", a.Handle, end+1)
	}
	return chunk, nil
}

func (j *journal) needsRecall() bool {
	if j.savedCheckpoint().Through > 0 {
		return true
	}
	for i := len(j.Messages) - 1; i >= 0; i-- {
		if j.Messages[i].SavedOutput != "" {
			return true
		}
	}
	return false
}
