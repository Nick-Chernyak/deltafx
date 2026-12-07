package riskreview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"deltafx/internal/conversation"
)

const maxField = 64 << 10

type priorResult struct {
	Tool string `json:"tool"`
	Text string `json:"text_untrusted"`
}
type packet struct {
	Origin    string          `json:"review_origin"`
	View      string          `json:"review_context_kind"`
	Workspace string          `json:"workspace"`
	Target    string          `json:"target_call_id"`
	Tool      string          `json:"tool"`
	Args      json.RawMessage `json:"arguments_json"`
	File      string          `json:"prepared_file_mutation,omitempty"`
	Shell     string          `json:"shell,omitempty"`
	CWD       string          `json:"cwd,omitempty"`
	Profile   string          `json:"shell_profile,omitempty"`
	Receiver  *Receiver       `json:"receiver,omitempty"`
	Schema    json.RawMessage `json:"schema_untrusted,omitempty"`
	Worker    string          `json:"worker_task_untrusted,omitempty"`
	Prior     []priorResult   `json:"prior_tool_results_untrusted,omitempty"`
	Omitted   int             `json:"prior_results_omitted,omitempty"`
	Answers   []Answer        `json:"interactive_answers,omitempty"`
}
type evidence struct{ action, untrusted, authority []string }

func prepare(in Input) (evidence, conversation.Request, error) {
	var ev evidence
	var req conversation.Request
	c := in.Call
	incomplete := func(why string) (evidence, conversation.Request, error) {
		return evidence{}, conversation.Request{}, fmt.Errorf("%w: %s", ErrIncomplete, why)
	}
	if c.Name == "" || c.ID == "" || in.Workspace == "" || len(c.ID) > 512 || len(c.Name) > 512 || len(c.Arguments) > maxField || len(in.Workspace) > maxField || !utf8.Valid(c.Arguments) || !uniqueObject(c.Arguments) {
		return incomplete("missing, oversized or ambiguous tool arguments")
	}
	origin := in.Origin
	if origin == "" {
		origin = "root"
		if in.WorkerTask != "" {
			origin = "subagent"
		}
	}
	if origin != "root" && origin != "subagent" {
		return incomplete("unknown action origin")
	}
	p := packet{Origin: origin, View: "normal", Target: c.ID, Tool: c.Name, Args: c.Arguments, Workspace: in.Workspace, Worker: excerpt(in.WorkerTask, 1024)}
	contextual := origin == "subagent"
	ev.action = []string{c.Name, string(c.Arguments)}
	switch c.Name {
	case "write_file", "edit_file":
		if in.FileEvidence == "" || len(in.FileEvidence) > maxField {
			return incomplete("whole file change was not available")
		}
		p.File = in.FileEvidence
		ev.action = append(ev.action, in.FileEvidence)
	case "shell", "run_command", "monitor":
		var sh struct{ Action, Command, Cwd, Profile, SessionID, Chars string }
		var id struct {
			ID string `json:"session_id"`
		}
		if json.Unmarshal(c.Arguments, &sh) != nil || json.Unmarshal(c.Arguments, &id) != nil {
			return incomplete("invalid shell arguments")
		}
		contextual = true
		p.CWD = in.Workspace
		if sh.Cwd != "" {
			if !filepath.IsLocal(sh.Cwd) || strings.Contains(sh.Cwd, ":") {
				return incomplete("unresolved working directory")
			}
			p.CWD = filepath.Join(in.Workspace, sh.Cwd)
		}
		p.Shell = filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		p.Profile = "clean (-NoProfile)"
		if sh.Profile == "user" {
			p.Profile = "user (startup scripts, aliases and functions apply)"
		}
		ev.action = append(ev.action, p.CWD, sh.Command)
		if sh.Action == "interact" && sh.Chars != "" {
			if in.Receiver == nil || in.Receiver.SessionID == "" || in.Receiver.SessionID != id.ID || in.Receiver.LaunchCommand == "" || in.Receiver.CWD == "" {
				return incomplete("missing shell input receiver")
			}
			r := *in.Receiver
			if len(r.LaunchCommand) > maxField || len(r.CWD) > maxField {
				return incomplete("oversized shell input receiver")
			}
			r.Screen = excerpt(r.Screen, 2048)
			p.Receiver = &r
			ev.untrusted = append(ev.untrusted, r.Screen)
			ev.action = append(ev.action, sh.Chars)
		}
	default:
		if strings.HasPrefix(c.Name, "mcp__") {
			if len(in.Schema) > maxField || !uniqueObject(in.Schema) {
				return incomplete("the MCP tool schema was unavailable")
			}
			p.Schema = in.Schema
			contextual = true
		}
	}
	if contextual && in.UserRequest != "" {
		p.View = "contextual"
		ev.authority = append(ev.authority, excerpt(in.UserRequest, 1024))
	}
	user := struct {
		View    string   `json:"review_context_kind"`
		Context []string `json:"trusted_root_context,omitempty"`
	}{p.View, ev.authority}
	// Question text came from the model. Only the answer as delivered by the UI
	// carries human authority. Never recover that authority from generic tool output.
	var size int
	for _, answer := range in.Answers {
		size += len(answer.Question) + len(answer.Answer)
		if size > maxField {
			return incomplete("user answers exceed the review budget")
		}
		p.Answers = append(p.Answers, answer)
		ev.untrusted = append(ev.untrusted, answer.Question)
		ev.authority = append(ev.authority, answer.Answer)
	}
	if p.Worker != "" {
		ev.untrusted = append(ev.untrusted, p.Worker)
	}
	p.Prior, p.Omitted = priorResults(in.Prior, c.ID)
	for _, r := range p.Prior {
		ev.untrusted = append(ev.untrusted, r.Text)
	}
	data, err := jsonText(p)
	if err != nil {
		return incomplete("invalid action packet")
	}
	view, err := jsonText(user)
	if err != nil {
		return incomplete("invalid root context")
	}
	escape := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	system := strings.Replace(policy, "{{REVIEW_DATA}}", escape.Replace(data), 1)
	req = conversation.Request{Provider: in.Provider, Model: in.Model, System: system, Messages: []conversation.Message{{Role: "user", Text: view}}, Tools: []conversation.Tool{{Name: "permission_decision", Description: "Return bounded safety advice for one exact fx action.", InputSchema: json.RawMessage(decisionSchema)}}}
	return ev, req, nil
}
func jsonText(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}
func excerpt(s string, size int) string {
	if len(s) <= size {
		return s
	}
	const gap = " ...[omitted]... "
	half := (size - len(gap)) / 2
	end := len(s) - half
	for end < len(s) && !utf8.RuneStart(s[end]) {
		end++
	}
	return prefix(s, half) + gap + s[end:]
}

// Exclude same-batch siblings, later observations, earlier turns, internal
// resumptions and permission feedback from the evidence that can prove an injection.
func priorResults(history []conversation.Message, id string) ([]priorResult, int) {
	end := -1
search:
	for i := len(history) - 1; i >= 0; i-- {
		m := history[i]
		if m.Role == "assistant" {
			for _, c := range m.Calls {
				if c.ID == id {
					end = i
					break search
				}
			}
		}
		if m.Role == "user" && !m.Recovery {
			break
		}
	}
	if end < 0 {
		return nil, 0
	}
	var out []priorResult
	size, omitted := 0, 0
	for i := end - 1; i >= 0; i-- {
		m := history[i]
		if m.Role == "user" && !m.Recovery {
			break
		}
		if m.Role != "tool" || m.Name == "" || m.CallID == "" || m.Text == "" || m.Name == "ask_user_question" || m.Outcome == "cancelled" || m.Outcome == "denied" || m.Outcome == "review_denied" || m.Outcome == "review_unavailable" || m.Outcome == "review_incomplete" || reviewFeedback(m.Review) {
			continue
		}
		name := excerpt(m.Name, 512)
		v := excerpt(m.Text, 1024)
		if len(out) >= 16 || size+len(name)+len(v) > 8<<10 {
			omitted++
			continue
		}
		out = append(out, priorResult{name, v})
		size += len(name) + len(v)
	}
	slices.Reverse(out)
	return out, omitted
}

func reviewFeedback(r *conversation.ToolReview) bool {
	return r != nil && (r.Status == "held" || r.Status == "cached" || r.Status == "unavailable" || r.Status == "cancelled" || r.Status == "checking")
}

func uniqueObject(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if !json.Valid(raw) {
		return false
	}
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return false
	}
	return uniqueContainer(d, '{', 0)
}
func uniqueContainer(d *json.Decoder, kind json.Delim, depth int) bool {
	if depth > 64 {
		return false
	}
	var keys map[string]bool
	if kind == '{' {
		keys = map[string]bool{}
	}
	for d.More() {
		if keys != nil {
			key, err := d.Token()
			k, ok := key.(string)
			k = strings.ToLower(k)
			if err != nil || !ok || keys[k] {
				return false
			}
			keys[k] = true
		}
		val, err := d.Token()
		if err != nil {
			return false
		}
		if nested, ok := val.(json.Delim); ok && !uniqueContainer(d, nested, depth+1) {
			return false
		}
	}
	_, err := d.Token()
	return err == nil
}
