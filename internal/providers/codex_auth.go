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
	ID, Model         string
	IsDefault, Hidden bool
}
type credentials struct{ Token, Account, DefaultModel string }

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

func codexAuth(parent context.Context, refresh bool) (credentials, error) {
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
	if err = call(1, "initialize", object{"clientInfo": object{"name": "deltafx", "version": "0.1"}, "capabilities": object{}}, &init); err != nil {
		return credentials{}, err
	}
	if err = json.NewEncoder(in).Encode(object{"method": "initialized"}); err != nil {
		return credentials{}, err
	}
	var status struct{ AuthMethod, AuthToken string }
	if err = call(2, "getAuthStatus", object{"includeToken": true, "refreshToken": refresh}, &status); err != nil {
		return credentials{}, err
	}
	if !strings.HasPrefix(strings.ToLower(status.AuthMethod), "chatgpt") || status.AuthToken == "" {
		return credentials{}, errors.New("sign in to Codex with ChatGPT using /login")
	}
	var list struct{ Data []modelInfo }
	if err = call(3, "model/list", object{}, &list); err != nil {
		return credentials{}, err
	}
	c := credentials{Token: status.AuthToken, Account: accountID(status.AuthToken)}
	var names []string
	for _, m := range list.Data {
		if m.Hidden {
			continue
		}
		id := m.Model
		if id == "" {
			id = m.ID
		}
		if id == "" {
			continue
		}
		names = append(names, id)
		if m.IsDefault {
			c.DefaultModel = id
		}
	}
	if len(names) == 0 {
		return credentials{}, errors.New("Codex has no available models")
	}
	if c.DefaultModel == "" {
		c.DefaultModel = names[0]
	}
	catalog.Lock()
	catalog.models = names
	catalog.Unlock()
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
