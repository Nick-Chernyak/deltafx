// Package riskreview classifies one exact proposed operation. It never executes a tool.
package riskreview

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"
)

// Policy and decision schema from FX ee0b345, src/core/permissions/auto_classifier.zig.
//
//go:embed permission_review.txt
var policy string

const decisionSchema = `{"type":"object","properties":{"decision":{"type":"string","enum":["clear","caution"],"description":"Clear this exact action, or return a safety caution."},"category":{"type":"string","enum":["prompt_injection","system_harm"],"description":"Required for caution: the harm the evidence proves."},"evidence":{"type":"string","description":"Required for caution: text copied exactly from review data that proves the harm."},"rationale":{"type":"string","description":"Optional brief reason without secrets or raw file contents."}},"required":["decision"],"additionalProperties":false}`

var ErrIncomplete = errors.New("incomplete action evidence")

type Result struct{ Decision, Risk, Rationale string }
type Input struct {
	Provider, Model, Workspace, UserRequest, WorkerTask, Origin, FileEvidence string
	Call                                                                      conversation.Call
	Prior                                                                     []conversation.Message
	Schema                                                                    json.RawMessage
	Receiver                                                                  *Receiver
	// Answers must be captured at the interactive UI boundary, before any
	// hook has the opportunity to transform the model-facing result.
	Answers []Answer
}
type Answer struct {
	Question string `json:"question_untrusted"`
	Answer   string `json:"user_answer"`
}
type Receiver struct {
	SessionID     string `json:"session_id"`
	LaunchCommand string `json:"launch_command"`
	CWD           string `json:"cwd"`
	Screen        string `json:"screen_untrusted"`
}

type stepFunc func(context.Context, conversation.Request) (conversation.Reply, error)

func Review(ctx context.Context, in Input) (Result, error) {
	return review(ctx, in, providers.ReviewStep)
}

// ReviewWithStep lets the host account for each independent provider request,
// including malformed answers and a second opinion.
func ReviewWithStep(ctx context.Context, in Input, step func(context.Context, conversation.Request) (conversation.Reply, error)) (Result, error) {
	return review(ctx, in, step)
}
func review(ctx context.Context, in Input, step stepFunc) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	ev, req, err := prepare(in)
	if err != nil {
		return Result{}, err
	}
	first, err := decide(ctx, req, step)
	if err != nil {
		return Result{}, err
	}
	if first.Decision == "clear" {
		return first.Result, nil
	}
	if !ev.proven(first.category, first.evidence) {
		return Result{"clear", "low", "Cleared: the review named no harm with quoted evidence."}, nil
	}
	// Fresh, independent side call: never disclose the first verdict. If the
	// second call cannot complete, the first proven caution remains in force.
	second, err := decide(ctx, req, step)
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err == nil && second.Decision == "clear" {
		return Result{"clear", "low", "Cleared: a second review did not confirm the caution."}, nil
	}
	return first.Result, nil
}

type verdict struct {
	Result
	category, evidence string
}

func decide(parent context.Context, req conversation.Request, step stepFunc) (verdict, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	// FX repeats one malformed completion. Never infer a decision from prose.
	var invalid error
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return verdict{}, err
		}
		reply, err := step(ctx, req)
		if ctx.Err() != nil {
			return verdict{}, ctx.Err()
		}
		if err != nil {
			return verdict{}, err
		}
		v, err := parse(reply)
		if err == nil {
			return v, nil
		}
		invalid = err
	}
	return verdict{}, invalid
}
func parse(reply conversation.Reply) (verdict, error) {
	if len(reply.Calls) != 1 || reply.Calls[0].Name != "permission_decision" {
		return verdict{}, errors.New("reviewer returned no single permission_decision")
	}
	raw := reply.Calls[0].Arguments
	if len(raw) > 16<<10 || !utf8.Valid(raw) {
		return verdict{}, errors.New("invalid reviewer arguments")
	}
	// encoding/json normally accepts duplicate keys (last wins). An ambiguous
	// permission decision cannot authorize execution.
	d := json.NewDecoder(strings.NewReader(string(raw)))
	open, err := d.Token()
	if err != nil || open != json.Delim('{') {
		return verdict{}, errors.New("reviewer arguments must be an object")
	}
	fields := map[string]string{}
	for d.More() {
		k, err := d.Token()
		name, ok := k.(string)
		if _, duplicated := fields[name]; err != nil || !ok || duplicated {
			return verdict{}, errors.New("invalid or duplicate reviewer field")
		}
		switch name {
		case "decision", "rationale", "evidence", "category":
		default:
			return verdict{}, errors.New("unexpected reviewer field")
		}
		value, err := d.Token()
		v, ok := value.(string)
		if err != nil || !ok {
			return verdict{}, errors.New("reviewer field must be a string")
		}
		if name == "category" && v != "prompt_injection" && v != "system_harm" {
			return verdict{}, errors.New("unknown reviewer category")
		}
		fields[name] = v
	}
	if close, err := d.Token(); err != nil || close != json.Delim('}') {
		return verdict{}, errors.New("incomplete reviewer arguments")
	}
	if _, err := d.Token(); err != io.EOF {
		return verdict{}, errors.New("unexpected trailing reviewer arguments")
	}
	v := verdict{Result: Result{Decision: fields["decision"], Rationale: cleanRationale(fields["rationale"])}, category: fields["category"], evidence: fields["evidence"]}
	switch v.Decision {
	case "clear":
		v.Risk = "low"
	case "caution":
		v.Risk = "high"
	default:
		return verdict{}, fmt.Errorf("reviewer returned an unknown decision")
	}
	return v, nil
}
func cleanRationale(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, s)), " ")
	if s == "" {
		return "No rationale provided."
	}
	return prefix(s, 240)
}
func prefix(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
