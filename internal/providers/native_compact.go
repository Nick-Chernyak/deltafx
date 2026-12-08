package providers

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"time"
)

// Claude's PreCompact API takes summary instructions from the stdout of a
// command hook. SDK control callbacks can veto the compact but their JSON
// output has no summary-instructions field. This local command adapts stdout
// to the same dfx callback that handles other hooks.
const compactHookCommand = `$ErrorActionPreference='Stop'
$utf8=[Text.UTF8Encoding]::new($false)
[Console]::InputEncoding=$utf8
[Console]::OutputEncoding=$utf8
try {
  $body=$utf8.GetBytes([Console]::In.ReadToEnd())
  $headers=@{Authorization=('Bearer ' + $env:DFX_CLAUDE_COMPACT_TOKEN)}
  $reply=Invoke-RestMethod -Uri $env:DFX_CLAUDE_COMPACT_URL -Method Post -ContentType 'application/json' -Headers $headers -Body $body
  if ($reply.decision -eq 'block') { [Console]::Error.WriteLine([string]$reply.reason); exit 2 }
  [Console]::Out.Write([string]$reply.instructions)
} catch {
  [Console]::Error.WriteLine('dfx could not prepare the compaction hook: ' + $_.Exception.Message)
  exit 2
}`

func installCompactHook(ctx context.Context, cmd *exec.Cmd, o NativeOptions) (func(), error) {
	// A blocked command is shown by name in the native /compact result. Keep
	// the command short, and pass UTF-8 PowerShell source in a private file.
	script, err := os.CreateTemp("", "dfx-precompact-*.ps1")
	if err != nil {
		return nil, err
	}
	_, writeErr := script.WriteString(compactHookCommand)
	closeErr := script.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(script.Name())
		return nil, errors.Join(writeErr, closeErr)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		_ = os.Remove(script.Name())
		return nil, err
	}
	token := rand.Text()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/compact" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		var input map[string]any
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&input); err != nil || input["session_id"] != o.SessionID || input["hook_event_name"] != "PreCompact" {
			http.Error(w, "Invalid PreCompact request", http.StatusBadRequest)
			return
		}
		out, err := o.Hook(r.Context(), "PreCompact", input)
		decision := object{}
		if err != nil {
			decision = object{"decision": "block", "reason": err.Error()}
		} else if out["decision"] == "block" {
			decision = object{"decision": "block", "reason": out["reason"]}
		} else if details, ok := out["hookSpecificOutput"].(map[string]any); ok {
			decision["instructions"], _ = details["additionalContext"].(string)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(decision)
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go server.Serve(listener)
	settings, _ := json.Marshal(object{"disableSkillShellExecution": true, "hooks": object{"PreCompact": []object{{"hooks": []object{{"type": "command", "shell": "powershell", "command": "& $env:DFX_CLAUDE_COMPACT_SCRIPT", "timeout": 600, "onFailure": "block"}}}}}})
	cmd.Args = append(cmd.Args, "--settings", string(settings))
	cmd.Env = append(cmd.Env, "DFX_CLAUDE_COMPACT_URL=http://"+listener.Addr().String()+"/compact", "DFX_CLAUDE_COMPACT_TOKEN="+token, "DFX_CLAUDE_COMPACT_SCRIPT="+script.Name())
	return func() { _ = server.Close(); _ = os.Remove(script.Name()) }, nil
}
