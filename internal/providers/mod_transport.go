package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"deltafx/internal/conversation"
	"golang.org/x/net/http/httpguts"
)

func allowedExtraHeader(key, value string) bool {
	switch strings.ToLower(key) {
	case "authorization", "proxy-authorization", "host", "connection", "content-length", "content-type", "transfer-encoding", "accept-encoding", "accept", "user-agent":
		return false
	}
	return httpguts.ValidHeaderFieldName(key) && httpguts.ValidHeaderFieldValue(value)
}
func (r modRoute) headers(ctx context.Context) (http.Header, error) {
	h := http.Header{}
	token := ""
	switch r.Auth.Type {
	case "bearer":
		token = os.Getenv(r.Auth.Env)
		if token == "" {
			return nil, fmt.Errorf("set %s for this provider", r.Auth.Env)
		}
	case "command":
		args := r.Auth.Command
		for _, arg := range args {
			if arg == "" || len(arg) > 1024 || strings.IndexByte(arg, 0) >= 0 {
				return nil, errors.New("invalid credential helper argument")
			}
		}
		exe := args[0]
		if !filepath.IsAbs(exe) && strings.ContainsAny(exe, `\/`) {
			for _, part := range strings.Split(filepath.ToSlash(exe), "/") {
				if part == ".." {
					return nil, errors.New("credential helper escapes the mod")
				}
			}
			if !filepath.IsLocal(exe) {
				return nil, errors.New("invalid helper path")
			}
			exe = filepath.Join(r.root, exe)
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cmd := exec.Command(exe, args[1:]...)
		cmd.Dir = r.root
		cmd.Stderr = io.Discard
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		stop, err := startChild(ctx, cmd)
		if err != nil {
			return nil, errors.New("could not start the configured credential helper")
		}
		b, readErr := io.ReadAll(io.LimitReader(out, (64<<10)+1))
		if len(b) > 64<<10 || readErr != nil {
			stop()
		}
		waitErr := cmd.Wait()
		stop()
		var got struct {
			Token   string
			Headers map[string]string
		}
		if readErr != nil || waitErr != nil || len(b) > 64<<10 || json.Unmarshal(b, &got) != nil || got.Token == "" {
			return nil, errors.New("credential helper did not return valid token JSON")
		}
		token = got.Token
		for k, v := range got.Headers {
			if !allowedExtraHeader(k, v) {
				return nil, errors.New("invalid helper header")
			}
			h.Set(k, v)
		}
	}
	if token != "" {
		if !httpguts.ValidHeaderFieldValue(token) {
			return nil, errors.New("invalid credential")
		}
		h.Set("Authorization", "Bearer "+token)
	}
	for k, slot := range r.Headers {
		v, ok := os.LookupEnv(slot.Env)
		if !ok {
			return nil, fmt.Errorf("set %s for this provider", slot.Env)
		}
		if !allowedExtraHeader(k, v) {
			return nil, errors.New("invalid configured header")
		}
		h.Set(k, v)
	}
	if r.Protocol == "anthropic-messages" && h.Get("anthropic-version") == "" {
		h.Set("anthropic-version", "2023-06-01")
	}
	return h, nil
}

func (r modRoute) jsonRequest(ctx context.Context, path string, body object, dest any) error {
	return r.request(ctx, path, body, "application/json", func(_ http.Header, reader io.Reader) error {
		b, err := io.ReadAll(reader)
		if err != nil {
			return err
		}
		if json.Unmarshal(b, dest) != nil {
			return errors.New("configured provider returned invalid JSON")
		}
		return nil
	})
}

func (r modRoute) request(ctx context.Context, path string, body object, accept string, receive func(http.Header, io.Reader) error) error {
	var data io.Reader
	method := "GET"
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		data = bytes.NewReader(b)
		method = "POST"
	}
	request, err := http.NewRequestWithContext(ctx, method, r.BaseURL+path, data)
	if err != nil {
		return err
	}
	request.Header, err = r.headers(ctx)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", accept)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	tr := &http.Transport{DialContext: (&net.Dialer{Timeout: msOr(r.Timeouts.Connect, 15*time.Second)}).DialContext, ResponseHeaderTimeout: msOr(r.Timeouts.First, 5*time.Minute)}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(request)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		failure := &providerHTTPError{code: resp.StatusCode, retryAfter: resp.Header.Get("Retry-After")}
		if body != nil && (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusRequestEntityTooLarge || resp.StatusCode == http.StatusTooManyRequests) {
			var data struct {
				Error struct{ Code, Type, Message string }
			}
			if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&data) == nil {
				if err := codexContextError(data.Error.Code); err != nil {
					return err
				}
				if r.Protocol == "anthropic-messages" && data.Error.Type == "invalid_request_error" && strings.HasPrefix(strings.ToLower(data.Error.Message), "prompt is too long:") {
					return &conversation.ContextLimitError{Message: "configured provider rejected the input length"}
				}
				failure.quota = exhaustedQuota(data.Error.Code) || exhaustedQuota(data.Error.Type)
			}
		}
		return failure
	}
	// Bound idle time during the body as well as total response size.
	var stalled atomic.Bool
	timer := time.AfterFunc(msOr(r.Timeouts.Stall, 60*time.Second), func() { stalled.Store(true); resp.Body.Close() })
	defer timer.Stop()
	err = receive(resp.Header, &providerReader{body: resp.Body, idle: msOr(r.Timeouts.Stall, 60*time.Second), timer: timer})
	if err != nil && stalled.Load() {
		return errProviderStall
	}
	return err
}

var errProviderStall = errors.New("configured provider response stalled")

type providerReader struct {
	body  io.Reader
	total int
	idle  time.Duration
	timer *time.Timer
}

func (r *providerReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	r.total += n
	if r.total > maxEventSize {
		return 0, errors.New("provider response exceeds 16 MiB")
	}
	if n > 0 {
		r.timer.Reset(r.idle)
	}
	return n, err
}

func configuredComplete(ctx context.Context, req conversation.Request, chunk func(string)) (conversation.Reply, error) {
	r, err := lookupMod(req.Provider)
	if err != nil {
		return conversation.Reply{}, err
	}
	return r.complete(ctx, req, chunk, false)
}

func (r modRoute) complete(ctx context.Context, req conversation.Request, chunk func(string), decisionOnly bool) (conversation.Reply, error) {
	model := req.Model
	if model == "" || model == "default" {
		s, err := r.selection(ctx, "")
		if err != nil {
			return conversation.Reply{}, err
		}
		model = s.Model
	}
	m := r.meta(model)
	if m.Vision != nil && !*m.Vision {
		for _, v := range req.Messages {
			if len(v.Images) > 0 {
				return conversation.Reply{}, errors.New("this model does not accept images")
			}
		}
	}
	if m.Tools != nil && !*m.Tools {
		req.Tools = nil
	}
	req.Model = model
	body, path, err := protocolBody(r.Protocol, req)
	if err != nil {
		return conversation.Reply{}, err
	}
	if m.MaxOutput > 0 {
		field := map[string]string{"openai-chat-completions": "max_tokens", "openai-responses": "max_output_tokens", "anthropic-messages": "max_tokens"}[r.Protocol]
		if r.Protocol == "openai-chat-completions" && m.LimitField == "max_completion_tokens" {
			field = m.LimitField
		}
		body[field] = m.MaxOutput
	}
	if len(req.Tools) > 0 && r.ChoiceMode == "send" {
		if r.Protocol == "anthropic-messages" {
			body["tool_choice"] = object{"type": "auto"}
		} else {
			body["tool_choice"] = "auto"
		}
	}
	if decisionOnly {
		if len(req.Tools) != 1 {
			return conversation.Reply{}, errors.New("configured reviewer does not accept a decision tool")
		}
		// Routes with omit mode can still supply a tool call. Some compatible
		// endpoints reject the tool_choice parameter entirely.
		if r.ChoiceMode == "send" {
			if r.Protocol == "anthropic-messages" {
				body["tool_choice"] = object{"type": "tool", "name": req.Tools[0].Name}
			} else {
				body["tool_choice"] = "required"
			}
		}
	}
	if req.Effort != "" {
		if _, ok := m.Efforts[req.Effort]; !ok {
			return conversation.Reply{}, errors.New("unavailable effort for this configured model")
		}
	}
	for _, fields := range []map[string]json.RawMessage{m.Request, m.Efforts[req.Effort]} {
		for k, v := range fields {
			if reservedField(r.Protocol, k) {
				return conversation.Reply{}, fmt.Errorf("model fragment overrides reserved field %q", k)
			}
			body[k] = v
		}
	}
	var reply conversation.Reply
	if r.Protocol == "openai-chat-completions" {
		reply, err = r.chatCompletion(ctx, path, body, chunk)
	} else {
		var raw json.RawMessage
		if err := r.jsonRequest(ctx, path, body, &raw); err != nil {
			return conversation.Reply{}, err
		}
		reply, err = protocolReply(r.Protocol, raw)
		if err == nil && chunk != nil && reply.Text != "" {
			chunk(reply.Text)
		}
	}
	reply.ContextWindow = m.ContextWindow
	if reply.Model == "" {
		reply.Model = model
	}
	reply.Effort = req.Effort
	return reply, err
}

func reservedField(protocol, key string) bool {
	switch key {
	case "model", "stream", "tools", "tool_choice":
		return true
	}
	switch protocol {
	case "openai-chat-completions":
		switch key {
		case "messages", "stream_options", "parallel_tool_calls", "max_tokens", "max_completion_tokens", "response_format", "store":
			return true
		}
	case "openai-responses":
		switch key {
		case "input", "instructions", "store", "parallel_tool_calls", "max_output_tokens", "include", "text", "conversation", "previous_response_id", "background", "prompt":
			return true
		}
	case "anthropic-messages":
		switch key {
		case "messages", "system", "max_tokens", "container", "mcp_servers":
			return true
		}
	}
	return false
}
