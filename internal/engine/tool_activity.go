package engine

import (
	"deltafx/internal/conversation"
	"encoding/json"
	"strings"
)

// Use the same event for a live call and its replay from the journal.
func toolStarted(call conversation.Call) Event {
	name, input := call.Name, call.Arguments
	var detail string
	if name == "toolbox" {
		var r toolboxRequest
		if json.Unmarshal(input, &r) == nil {
			switch {
			case r.Run != "" && r.Run != "toolbox":
				name, input = r.Run, r.Arguments
			case r.Open != "":
				detail = "open " + r.Open
			case r.Search != nil:
				detail = "search " + *r.Search
			}
		}
	}
	if detail == "" {
		var args struct{ Path, Pattern, Command, Query, Name, Action, URL, Resource string }
		if json.Unmarshal(input, &args) == nil {
			for _, v := range []string{args.Command, args.Path, args.Pattern, args.Query, args.Name, args.Action, args.URL, args.Resource} {
				if v != "" {
					detail = v
					break
				}
			}
		}
	}
	label := name
	if detail != "" {
		label += " · " + clampText(strings.Join(strings.Fields(detail), " "), 115)
	}
	return Event{Kind: "tool", ToolID: call.ID, ToolName: name, Input: string(input), Text: label, Status: "running"}
}
