package providers

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"deltafx/internal/conversation"
)

type providerHTTPError struct {
	code       int
	retryAfter string
	quota      bool
}

func (e *providerHTTPError) Error() string {
	return fmt.Sprintf("configured provider returned HTTP %d", e.code)
}

func exhaustedQuota(code string) bool {
	switch code {
	case "insufficient_quota", "quota_exceeded", "billing_hard_limit_reached", "out_of_credits":
		return true
	}
	return false
}

func retryChat(err error) (bool, time.Duration) {
	var failure *providerHTTPError
	if errors.As(err, &failure) {
		c := failure.code
		if !(c == 429 && !failure.quota || c >= 500 && c <= 599 && c != 501 && c != 505) {
			return false, 0
		}
		if n, err := strconv.ParseUint(strings.TrimSpace(failure.retryAfter), 10, 64); err == nil {
			return true, time.Duration(min(n, 30)) * time.Second
		}
		if date, err := http.ParseTime(failure.retryAfter); err == nil {
			return true, min(30*time.Second, max(0, time.Until(date)))
		}
		return true, 0
	}
	var network *net.OpError
	var timeout net.Error
	return errors.As(err, &network) || errors.As(err, &timeout) && timeout.Timeout() || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || errors.Is(err, errProviderStall), 0
}

func (r modRoute) chatCompletion(parent context.Context, path string, body object, chunk func(string)) (conversation.Reply, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	backoff := time.Second
	for {
		var reply conversation.Reply
		err := r.request(ctx, path, body, "text/event-stream, application/json", func(h http.Header, wire io.Reader) error {
			reader := bufio.NewReader(wire)
			mime := strings.ToLower(strings.TrimSpace(strings.SplitN(h.Get("Content-Type"), ";", 2)[0]))
			// Compatible endpoints sometimes return a single JSON completion
			// even for stream:true, including with a generic content type.
			if mime != "text/event-stream" {
				for {
					b, err := reader.Peek(1)
					if err != nil {
						return err
					}
					if !strings.ContainsRune(" \r\n\t", rune(b[0])) {
						break
					}
					_, _ = reader.Discard(1)
				}
				prefix, _ := reader.Peek(1)
				if mime == "application/json" || prefix[0] == '{' {
					data, err := io.ReadAll(reader)
					if err != nil {
						return err
					}
					reply, err = protocolReply(r.Protocol, data)
					if err == nil && chunk != nil && reply.Text != "" {
						chunk(reply.Text)
					}
					return err
				}
			}
			var err error
			reply, err = readChatStream(reader, chunk)
			return err
		})
		if err == nil {
			return reply, nil
		}
		if ctx.Err() != nil {
			return reply, ctx.Err()
		}
		retry, delay := retryChat(err)
		if !retry || reply.Text != "" {
			return reply, err
		}
		if delay <= 0 {
			delay = backoff
			backoff = min(2*backoff, 30*time.Second)
		}
		wait := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			wait.Stop()
			return reply, ctx.Err()
		case <-wait.C:
		}
	}
}

type chatFunctionDelta struct {
	Index    *int
	ID, Type string
	Function struct{ Name, Arguments string }
}

type chatDelta struct {
	Content, Refusal string
	Calls            []chatFunctionDelta `json:"tool_calls"`
}

type chatFunction struct {
	id              string
	name, arguments strings.Builder
}

type chatStream struct {
	text          strings.Builder
	calls         map[int]*chatFunction
	model, finish string
	usage         wireUsage
	chunk         func(string)
}

func (s *chatStream) accept(data []byte) error {
	var event struct {
		Model   string
		Error   *struct{ Code, Type, Message string }
		Choices []struct {
			Index  int
			Delta  chatDelta
			Finish string `json:"finish_reason"`
		}
		Usage *wireUsage
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return fmt.Errorf("invalid Chat Completions event: %w", err)
	}
	if e := event.Error; e != nil {
		if err := codexContextError(e.Code); err != nil {
			return err
		}
		switch e.Code {
		case "server_error", "overloaded_error":
			return &providerHTTPError{code: 503}
		case "rate_limit_exceeded":
			return &providerHTTPError{code: 429}
		}
		return fmt.Errorf("Chat Completions stream error: %s", e.Message)
	}
	if event.Choices == nil || len(event.Choices) > 1 || len(event.Choices) == 1 && event.Choices[0].Index != 0 {
		return errors.New("invalid choices in Chat Completions stream")
	}
	if len(event.Choices) == 0 && (event.Usage == nil || s.finish == "") {
		return errors.New("unexpected Chat Completions usage trailer")
	}
	if event.Model != "" {
		if s.model != "" && s.model != event.Model {
			return errors.New("model changed within Chat Completions stream")
		}
		s.model = event.Model
	}
	if event.Usage != nil {
		s.usage = *event.Usage
	}
	for _, choice := range event.Choices {
		d := choice.Delta
		if s.finish != "" {
			if d.Content != "" || d.Refusal != "" || len(d.Calls) > 0 || (choice.Finish != "" && choice.Finish != s.finish) {
				return errors.New("Chat Completions sent conflicting data after the finish reason")
			}
			continue
		}
		text := d.Content + d.Refusal
		if text != "" {
			s.text.WriteString(text)
			if s.chunk != nil {
				s.chunk(text)
			}
		}
		var seen [128]bool
		for _, c := range d.Calls {
			if c.Index == nil || *c.Index < 0 || *c.Index >= 128 || (c.Type != "" && c.Type != "function") {
				return errors.New("invalid Chat Completions tool index or type")
			}
			if seen[*c.Index] {
				return errors.New("repeated tool index in a Chat Completions delta")
			}
			seen[*c.Index] = true
			f := s.calls[*c.Index]
			if f == nil {
				f = &chatFunction{}
				s.calls[*c.Index] = f
			}
			if c.ID != "" {
				if f.id != "" && f.id != c.ID {
					return errors.New("conflicting Chat Completions tool ID")
				}
				f.id = c.ID
			}
			f.name.WriteString(c.Function.Name)
			f.arguments.WriteString(c.Function.Arguments)
		}
		s.finish = choice.Finish
	}
	return nil
}

func (s *chatStream) result(err error) (conversation.Reply, error) {
	reply := conversation.Reply{Text: s.text.String(), Model: s.model}
	s.usage.apply(&reply, "openai-chat-completions")
	if err != nil {
		return reply, err
	}
	switch s.finish {
	case "":
		return reply, io.ErrUnexpectedEOF
	case "length":
		return reply, &conversation.IncompleteError{Reason: "max_output_tokens"}
	case "content_filter":
		return reply, &conversation.IncompleteError{Reason: "content_filter"}
	case "tool_calls", "stop":
	default:
		return reply, fmt.Errorf("unknown Chat Completions finish reason %q", s.finish)
	}
	if (s.finish == "tool_calls") != (len(s.calls) > 0) {
		return reply, errors.New("Chat Completions finish reason disagrees with tool calls")
	}
	seen := map[string]bool{}
	var calls []conversation.Call
	for i := 0; i < len(s.calls); i++ {
		f := s.calls[i]
		if f == nil || f.name.Len() == 0 {
			return reply, errors.New("incomplete Chat Completions tool name or index")
		}
		if f.id == "" {
			f.id = "call_" + rand.Text()
		}
		var args map[string]json.RawMessage
		raw := json.RawMessage(f.arguments.String())
		if seen[f.id] || json.Unmarshal(raw, &args) != nil || args == nil {
			return reply, errors.New("invalid Chat Completions tool ID or arguments")
		}
		seen[f.id] = true
		calls = append(calls, conversation.Call{ID: f.id, Name: f.name.String(), Arguments: raw})
	}
	if reply.Text == "" && len(calls) == 0 {
		return reply, errors.New("provider returned an empty reply")
	}
	reply.Calls = calls
	return reply, nil
}

func readChatStream(reader io.Reader, chunk func(string)) (conversation.Reply, error) {
	s := chatStream{calls: map[int]*chatFunction{}, chunk: chunk}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 16<<10), 1<<20)
	var event strings.Builder
	dispatch := func() (bool, error) {
		if event.Len() == 0 {
			return false, nil
		}
		data := strings.TrimSpace(event.String())
		event.Reset()
		if data == "[DONE]" {
			return true, nil
		}
		return false, s.accept([]byte(data))
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			done, err := dispatch()
			if done || err != nil {
				return s.result(err)
			}
		} else if field, ok := strings.CutPrefix(line, "data:"); ok {
			field = strings.TrimPrefix(field, " ")
			if event.Len()+len(field)+1 > 1<<20 {
				return s.result(errors.New("Chat Completions event exceeds 1 MiB"))
			}
			event.WriteString(field)
			event.WriteByte('\n')
		}
	}
	if err := scanner.Err(); err != nil {
		return s.result(err)
	}
	_, err := dispatch()
	return s.result(err)
}
