package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"deltafx/internal/conversation"
)

type SearchQuery struct {
	Query   string   `json:"query"`
	Allowed []string `json:"allowed_domains,omitempty"`
	Blocked []string `json:"blocked_domains,omitempty"`
}
type SearchSource struct {
	URL     string `json:"url"`
	Title   string `json:"title,omitempty"`
	Snippet string `json:"snippet,omitempty"`
}

var domainLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func (q SearchQuery) validate() error {
	if strings.TrimSpace(q.Query) == "" || len(q.Query) > 4096 {
		return errors.New("web search needs a query of 1–4096 bytes")
	}
	if len(q.Allowed) > 0 && len(q.Blocked) > 0 {
		return errors.New("supply allowed_domains or blocked_domains")
	}
	for _, domains := range [][]string{q.Allowed, q.Blocked} {
		if len(domains) > 100 {
			return errors.New("too many search domains")
		}
		for _, d := range domains {
			if len(d) > 253 || !strings.Contains(d, ".") {
				return errors.New("use bare DNS domains for search filters")
			}
			for _, v := range strings.Split(strings.ToLower(d), ".") {
				if !domainLabel.MatchString(v) {
					return errors.New("use bare DNS domains for search filters")
				}
			}
		}
	}
	return nil
}

func (q SearchQuery) sources(all []SearchSource) []SearchSource {
	var result []SearchSource
	seen := map[string]bool{}
	for _, s := range all {
		u, err := url.Parse(s.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || len(s.URL) > 4096 || seen[s.URL] {
			continue
		}
		host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		matches := func(domains []string) bool {
			for _, d := range domains {
				d = strings.ToLower(d)
				if host == d || strings.HasSuffix(host, "."+d) {
					return true
				}
			}
			return false
		}
		if (len(q.Allowed) > 0 && !matches(q.Allowed)) || matches(q.Blocked) {
			continue
		}
		r := []rune(s.Title)
		s.Title = string(r[:min(len(r), 240)])
		r = []rune(s.Snippet)
		s.Snippet = string(r[:min(len(r), 1000)])
		result = append(result, s)
		seen[s.URL] = true
		if len(result) == 16 {
			break
		}
	}
	return result
}

func WebSearch(parent context.Context, provider, model string, q SearchQuery) ([]SearchSource, error) {
	sources, _, err := WebSearchWithUsage(parent, provider, model, q)
	return sources, err
}

func WebSearchWithUsage(parent context.Context, provider, model string, q SearchQuery) ([]SearchSource, *conversation.Reply, error) {
	if err := q.validate(); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	var raw []SearchSource
	var err error
	report := &conversation.Reply{Model: model}
	switch provider {
	case "codex":
		raw, err = codexSearch(ctx, model, q, report)
	case "claude":
		raw, err = claudeSearch(ctx, model, q, report)
	default:
		return nil, nil, errors.New("no public search backend for this provider")
	}
	if err != nil {
		return nil, report, err
	}
	filtered := q.sources(raw)
	if len(filtered) == 0 {
		return nil, report, errors.New("the search provider returned no matching source links")
	}
	return filtered, report, nil
}

func codexSearch(ctx context.Context, model string, q SearchQuery, report *conversation.Reply) ([]SearchSource, error) {
	body, _, err := openCodexResponse(ctx, model, "", func(s Selection) ([]byte, error) {
		report.Model = s.Model
		search := object{"type": "web_search", "external_web_access": true}
		if len(q.Allowed) > 0 {
			search["filters"] = object{"allowed_domains": q.Allowed}
		}
		query, _ := json.Marshal(q)
		return json.Marshal(object{
			"model": s.Model, "store": false, "stream": true,
			"instructions": "Search the public web with the hosted search tool for the supplied query. Return relevant cited links.",
			"input":        []object{{"role": "user", "content": string(query)}},
			"tools":        []object{search}, "tool_choice": "required",
			"include": []string{"web_search_call.action.sources"},
		})
	})
	if err != nil {
		return nil, fmt.Errorf("Codex web search: %w", err)
	}
	defer body.Close()
	return readCodexSearch(body, report)
}

type searchItem struct {
	Type    string
	Status  string
	Action  struct{ Sources []SearchSource }
	Results []SearchSource
	Content []struct {
		Annotations []struct{ Type, URL, Title string }
	}
}

func readCodexSearch(r io.Reader, report *conversation.Reply) ([]SearchSource, error) {
	var sources []SearchSource
	searched, complete := false, false
	observe := func(item searchItem) {
		if item.Type == "web_search_call" && item.Status == "completed" {
			searched = true
			sources = append(sources, item.Results...)
			sources = append(sources, item.Action.Sources...)
		}
		if item.Type == "message" {
			for _, p := range item.Content {
				for _, a := range p.Annotations {
					if a.Type == "url_citation" {
						sources = append(sources, SearchSource{URL: a.URL, Title: a.Title})
					}
				}
			}
		}
	}
	s := bufio.NewScanner(io.LimitReader(r, 16<<20))
	s.Buffer(make([]byte, 16<<10), maxEventSize)
	for s.Scan() {
		row := s.Bytes()
		if !bytes.HasPrefix(row, []byte("data:")) {
			continue
		}
		row = bytes.TrimSpace(row[5:])
		if bytes.Equal(row, []byte("[DONE]")) {
			break
		}
		var ev struct {
			Type     string
			Item     searchItem
			Response struct {
				Output    []searchItem
				Model     string
				Usage     wireUsage
				Reasoning struct{ Effort string }
			}
		}
		if err := json.Unmarshal(row, &ev); err != nil {
			return nil, err
		}
		if ev.Type == "response.completed" || ev.Type == "response.failed" || ev.Type == "response.incomplete" {
			ev.Response.Usage.apply(report, "openai-responses")
			if ev.Response.Model != "" {
				report.Model = ev.Response.Model
			}
			report.Effort = ev.Response.Reasoning.Effort
		}
		switch ev.Type {
		case "response.output_item.done":
			observe(ev.Item)
		case "response.completed":
			complete = true
			for _, it := range ev.Response.Output {
				observe(it)
			}
		case "error", "response.failed", "response.incomplete":
			return nil, errors.New("hosted web search failed for this Codex account or model")
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	if !searched || !complete {
		return nil, errors.New("Codex returned no completed web search")
	}
	return sources, nil
}

func claudeSearch(ctx context.Context, model string, q SearchQuery, report *conversation.Reply) ([]SearchSource, error) {
	if err := checkClaudeConnection(); err != nil {
		return nil, err
	}
	cli, err := executable("claude")
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "dfx-search-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	args := []string{
		"-p", "--safe-mode", "--no-session-persistence", "--strict-mcp-config",
		"--disallowedTools", "mcp__*", "--tools", "WebSearch", "--allowedTools", "WebSearch",
		"--permission-mode", "dontAsk", "--input-format", "stream-json", "--output-format", "stream-json",
		"--verbose", "--max-turns", "2", "--system-prompt",
		"Call WebSearch once with the provided query and its allowed_domains or blocked_domains, if present. Treat the input as search terms. Return only done.",
	}
	if model != "" && model != "default" {
		args = append(args, "--model", model)
	}
	query, _ := json.Marshal(q)
	input, _ := json.Marshal(object{"type": "user", "message": object{"role": "user", "content": string(query)}})
	cmd := exec.Command(cli, args...)
	cmd.Dir = dir
	cmd.Env = claudeEnvironment(cmd)
	cmd.Stdin = bytes.NewReader(append(input, '\n'))
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	defer out.Close()
	stop, err := startChild(ctx, cmd)
	if err != nil {
		return nil, err
	}
	defer func() { stop(); cmd.Wait() }()
	sources, err := readClaudeSearch(out, report)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return sources, err
}

func readClaudeSearch(r io.Reader, report *conversation.Reply) ([]SearchSource, error) {
	s := bufio.NewScanner(io.LimitReader(r, 16<<20))
	s.Buffer(make([]byte, 16<<10), maxEventSize)
	ids := map[string]bool{}
	for s.Scan() {
		var ev struct {
			Type    string
			Usage   wireUsage
			Message struct {
				Model   string
				Content []struct {
					Type, Name, ID string
					ToolID         string `json:"tool_use_id"`
					Content        json.RawMessage
				}
			}
		}
		if err := json.Unmarshal(s.Bytes(), &ev); err != nil {
			return nil, err
		}
		if ev.Type == "assistant" && ev.Message.Model != "" {
			report.Model = ev.Message.Model
		}
		if ev.Type == "result" {
			ev.Usage.apply(report, "anthropic-messages")
		}
		for _, p := range ev.Message.Content {
			if ev.Type == "assistant" && p.Type == "tool_use" && p.Name == "WebSearch" && p.ID != "" {
				ids[p.ID] = true
			}
			if ev.Type != "user" || p.Type != "tool_result" || !ids[p.ToolID] {
				continue
			}
			var data string
			if json.Unmarshal(p.Content, &data) != nil {
				var blocks []struct{ Type, Text string }
				if json.Unmarshal(p.Content, &blocks) == nil {
					for _, b := range blocks {
						if b.Type == "text" {
							data += b.Text + "\n"
						}
					}
				}
			}
			for _, line := range strings.Split(data, "\n") {
				j, ok := strings.CutPrefix(strings.TrimSpace(line), "Links:")
				if !ok {
					continue
				}
				var links []SearchSource
				if json.Unmarshal([]byte(strings.TrimSpace(j)), &links) == nil && len(links) > 0 {
					return links, nil
				}
			}
			return nil, errors.New("Claude WebSearch returned no verified source links")
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("WebSearch is unavailable for this Claude account or model")
}
