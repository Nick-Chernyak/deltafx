package providers

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

func nativeID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// NativeFork lets Claude Code copy precisely the requested prefix into its
// own session store. --resume-session-at is the CLI flag for the Agent SDK's
// resumeSessionAt option. A local command materializes the child without an
// assistant generation or a turn in its parent.
func NativeFork(parent context.Context, workspace, parentID, throughMessageID string) (string, error) {
	if workspace == "" || parentID == "" || throughMessageID == "" {
		return "", errors.New("fork requires a workspace, parent session and exact native message cursor")
	}
	if err := checkClaudeConnection(); err != nil {
		return "", err
	}
	cli, err := executable("claude")
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	child := nativeID()
	cmd := nativeForkCommand(cli, workspace, parentID, throughMessageID, child)
	return runNativeFork(ctx, cmd, child)
}

func nativeForkCommand(cli, workspace, parentID, throughMessageID, child string) *exec.Cmd {
	cmd := exec.Command(cli, "--print", "--safe-mode", "--strict-mcp-config", "--tools", "", "--permission-mode", "dontAsk",
		"--resume", parentID, "--resume-session-at", throughMessageID, "--fork-session", "--session-id", child,
		"--input-format", "stream-json", "--output-format", "stream-json", "--verbose")
	cmd.Dir = workspace
	cmd.Env = claudeEnvironment(cmd)
	// This built-in is resolved by the CLI and cannot be dispatched as an
	// unknown skill. The response includes the newly created native session ID.
	var input bytes.Buffer
	writer := json.NewEncoder(&input)
	_ = writer.Encode(nativeInitialize(false))
	_ = writer.Encode(object{"type": "user", "uuid": nativeID(), "session_id": child, "parent_tool_use_id": nil, "message": object{"role": "user", "content": "/context"}})
	cmd.Stdin = &input
	cmd.WaitDelay = time.Second
	return cmd
}

func runNativeFork(ctx context.Context, cmd *exec.Cmd, child string) (string, error) {
	var diagnostic boundedNativeError
	cmd.Stderr = &diagnostic
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	defer out.Close()
	stop, err := startChild(ctx, cmd)
	if err != nil {
		return "", err
	}
	defer stop()
	dec := json.NewDecoder(out)
	var completed bool
	var localErr string
	for {
		var wire nativeWire
		if err = dec.Decode(&wire); err != nil {
			if err != io.EOF {
				stop()
			}
			break
		}
		if wire.Type == "result" {
			completed = wire.SessionID == child && wire.Subtype == "success" && !wire.IsError
			if !completed {
				localErr = wire.Result
				if localErr == "" {
					localErr = strings.Join(wire.Errors, "; ")
				}
			}
		}
	}
	runErr := cmd.Wait()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != io.EOF {
		return "", fmt.Errorf("read Claude fork result: %w", err)
	}
	if runErr != nil {
		return "", fmt.Errorf("Claude Code could not fork at the selected message: %w%s", runErr, diagnostic.detail())
	}
	if !completed {
		return "", fmt.Errorf("Claude Code did not confirm the requested fork: %s", localErr)
	}
	return child, nil
}
