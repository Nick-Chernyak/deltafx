package engine

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"deltafx/internal/conversation"
)

// Absolute paths in the current workspace use its existing root. For a path
// outside it the caller must first obtain approval for the original arguments.
func readLocation(workspace string, call conversation.Call) (dir string, scoped conversation.Call, external bool, err error) {
	switch call.Name {
	case "read_file", "glob_files", "grep_files", "list_files":
	default:
		return workspace, call, false, nil
	}
	var args map[string]json.RawMessage
	if err = json.Unmarshal(call.Arguments, &args); err != nil {
		return
	}
	var path string
	if v := args["path"]; v != nil {
		if err = json.Unmarshal(v, &path); err != nil {
			return
		}
	}
	if !filepath.IsAbs(path) {
		return workspace, call, false, nil
	}
	path = filepath.Clean(path)
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || volume[1] != ':' || strings.Contains(path[len(volume):], ":") {
		return "", call, false, errors.New("use a regular path on a local Windows drive")
	}
	relative, relErr := filepath.Rel(workspace, path)
	dir = workspace
	if relErr != nil || !filepath.IsLocal(relative) {
		external = true
		// grep accepts a single file as well as a directory. Resolve its
		// starting point lexically so approval always precedes filesystem I/O.
		// WalkDir starts at this basename and never enumerates its siblings.
		if (call.Name == "read_file" || call.Name == "grep_files") && filepath.Dir(path) != path {
			dir, relative = filepath.Dir(path), filepath.Base(path)
		} else {
			dir, relative = path, "."
		}
	}
	args["path"], err = json.Marshal(relative)
	if err != nil {
		return
	}
	scoped = call
	scoped.Arguments, err = json.Marshal(args)
	return
}
