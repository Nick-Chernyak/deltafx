package engine

import (
	"encoding/json"
	"path/filepath"

	"deltafx/internal/conversation"
)

// Resolve file tools and shell working directories before admission. Reads
// receive a bounded search root; mutations keep the target for the undo log.
func toolLocation(workspace string, call conversation.Call) (dir string, scoped conversation.Call, external bool, err error) {
	key := "path"
	read := false
	switch call.Name {
	case "read_file", "glob_files", "grep_files", "list_files":
		read = true
	case "write_file", "edit_file":
	case "shell", "run_command":
		key = "cwd"
	default:
		return workspace, call, false, nil
	}
	var args map[string]json.RawMessage
	if err = json.Unmarshal(call.Arguments, &args); err != nil {
		return
	}
	var path string
	if v := args[key]; v != nil {
		if err = json.Unmarshal(v, &path); err != nil {
			return
		}
	}
	if path == "" {
		return workspace, call, false, nil
	}
	relative, external, err := localToolPath(workspace, path)
	if err != nil {
		return "", call, false, err
	}
	dir = workspace
	if !external && relative == path {
		return workspace, call, false, nil
	}
	if external && read {
		path = relative
		// grep accepts a single file as well as a directory. Resolve its
		// starting point lexically so approval always precedes filesystem I/O.
		// WalkDir starts at this basename and never enumerates its siblings.
		if (call.Name == "read_file" || call.Name == "grep_files") && filepath.Dir(path) != path {
			dir, relative = filepath.Dir(path), filepath.Base(path)
		} else {
			dir, relative = path, "."
		}
	}
	args[key], err = json.Marshal(relative)
	if err != nil {
		return
	}
	scoped = call
	scoped.Arguments, err = json.Marshal(args)
	return
}
