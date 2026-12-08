package providers

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"deltafx/internal/winproc"
)

type modelInfo struct {
	ContextWindow                                               int
	ID, Model, DisplayName, Description, DefaultReasoningEffort string
	IsDefault, Hidden                                           bool
	SupportedReasoningEfforts                                   []struct{ ReasoningEffort string }
}
type credentials struct {
	Token, Account string
	Models         []modelInfo
}

// Keep provider processes and their children tied to the caller's lifetime.
func startChild(ctx context.Context, cmd *exec.Cmd) (func(), error) {
	release, err := winproc.StartTree(cmd)
	if err != nil {
		return nil, err
	}
	var once sync.Once
	stop := func() { once.Do(release) }
	off := context.AfterFunc(ctx, stop)
	return func() { off(); stop() }, nil
}

func codexInfo(parent context.Context, token, refresh bool) (credentials, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	exe, err := executable("codex")
	if err != nil {
		return credentials{}, err
	}
	dir, err := os.MkdirTemp("", "dfx-codex-")
	if err != nil {
		return credentials{}, err
	}
	defer os.RemoveAll(dir)
	cmd := exec.Command(exe, "app-server", "--listen", "stdio://")
	cmd.Dir = dir
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return credentials{}, err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return credentials{}, err
	}
	defer out.Close()
	closeTree, err := startChild(ctx, cmd)
	if err != nil {
		return credentials{}, err
	}
	defer func() { in.Close(); closeTree(); _ = cmd.Wait() }()
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 16<<10), maxEventSize)
	call := func(id int, method string, params any, dest any) error {
		if err := json.NewEncoder(in).Encode(object{"id": id, "method": method, "params": params}); err != nil {
			return err
		}
		for scan.Scan() {
			var m struct {
				ID            *int
				Method        string
				Result, Error json.RawMessage
			}
			if json.Unmarshal(scan.Bytes(), &m) != nil || m.ID == nil || *m.ID != id || m.Method != "" {
				continue
			}
			if len(m.Error) > 0 && string(m.Error) != "null" {
				return fmt.Errorf("Codex CLI rejected %s; update the CLI or sign in again", method)
			}
			return json.Unmarshal(m.Result, dest)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := scan.Err(); err != nil {
			return err
		}
		return errors.New("Codex CLI disconnected during sign-in lookup")
	}
	var init json.RawMessage
	if err = call(1, "initialize", object{"clientInfo": object{"name": "deltafx", "version": "0.7.10"}, "capabilities": object{}}, &init); err != nil {
		return credentials{}, err
	}
	if err = json.NewEncoder(in).Encode(object{"method": "initialized"}); err != nil {
		return credentials{}, err
	}
	var c credentials
	if token {
		var status struct{ AuthMethod, AuthToken string }
		if err = call(2, "getAuthStatus", object{"includeToken": true, "refreshToken": refresh}, &status); err != nil {
			return c, err
		}
		if !strings.HasPrefix(strings.ToLower(status.AuthMethod), "chatgpt") || status.AuthToken == "" {
			return c, errors.New("sign in to Codex with ChatGPT using /login")
		}
		c.Token, c.Account = status.AuthToken, accountID(status.AuthToken)
	}
	params := object{}
	seen := map[string]bool{}
	for page := 0; ; page++ {
		var list struct {
			Data       []modelInfo
			NextCursor string
		}
		if err = call(3+page, "model/list", params, &list); err != nil {
			return credentials{}, err
		}
		c.Models = append(c.Models, list.Data...)
		if list.NextCursor == "" {
			break
		}
		if seen[list.NextCursor] {
			return credentials{}, errors.New("Codex repeated a model catalog page")
		}
		seen[list.NextCursor] = true
		params["cursor"] = list.NextCursor
	}
	if len(c.Models) == 0 {
		return credentials{}, errors.New("Codex has no available models")
	}
	return c, nil
}

// The token comes directly from the signed-in CLI. Its claim only supplies the
// optional account header to the same fixed HTTPS service that validates it.
func accountID(token string) string {
	p := strings.Split(token, ".")
	if len(p) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(p[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Auth struct {
			Account string `json:"chatgpt_account_id"`
		} `json:"https://api.openai.com/auth"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return ""
	}
	s := claims.Auth.Account
	if len(s) > 128 || strings.ContainsAny(s, "\r\n") {
		return ""
	}
	return s
}
