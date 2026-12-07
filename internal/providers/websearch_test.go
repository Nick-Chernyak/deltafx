package providers

import (
	"context"
	"deltafx/internal/conversation"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSearchQueryValidationAndDomains(t *testing.T) {
	for _, q := range []SearchQuery{
		{Query: "   "}, {Query: "a", Allowed: []string{"https://go.dev"}},
		{Query: "a", Blocked: []string{"go.dev"}, Allowed: []string{"a.test"}},
		{Query: "a", Allowed: []string{"go.dev:8080"}}, {Query: "a", Blocked: []string{"*.org"}},
	} {
		if q.validate() == nil {
			t.Errorf("accepted %+v", q)
		}
	}
	query := SearchQuery{Query: "tour", Allowed: []string{"Go.Dev"}}
	if err := query.validate(); err != nil {
		t.Fatal(err)
	}
	all := []SearchSource{{URL: "https://pkg.go.dev/fmt", Title: "Format"}, {URL: "https://go.dev/tour"}, {URL: "https://go.dev/tour"}, {URL: "https://notgo.dev"}, {URL: "file://go.dev/a"}, {URL: "https://go.dev@go.dev/a"}}
	if got := query.sources(all); len(got) != 2 || got[0].URL != all[0].URL {
		t.Fatal(got)
	}
	if got := (SearchQuery{Blocked: []string{"go.dev"}}).sources(all); len(got) != 1 || got[0].URL != "https://notgo.dev" {
		t.Fatal(got)
	}
}

func TestSearchSourcesComeFromProviderTools(t *testing.T) {
	web := "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"web_search_call\",\"status\":\"completed\",\"action\":{\"sources\":[{\"url\":\"https://go.dev/tour\"}]}}}\n"
	complete := "data: {\"type\":\"response.completed\",\"response\":{\"output\":[{\"type\":\"message\",\"content\":[{\"annotations\":[{\"type\":\"url_citation\",\"url\":\"https://go.dev/\",\"title\":\"Go\"}]}]}]}}\n"
	var report conversation.Reply
	got, err := readCodexSearch(strings.NewReader(web+complete), &report)
	if err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
	for _, partial := range []string{web, complete} {
		if _, err = readCodexSearch(strings.NewReader(partial), &report); err == nil {
			t.Fatal("accepted incomplete search")
		}
	}
	assistant := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"WebSearch"}]}}` + "\n"
	result := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"Links: [{\"url\":\"https://go.dev/tour\",\"title\":\"Tour\"}]"}]}}` + "\n"
	got, err = readClaudeSearch(strings.NewReader(assistant+result), &report)
	if err != nil || len(got) != 1 || got[0].Title != "Tour" {
		t.Fatal(got, err)
	}
	if _, err = readClaudeSearch(strings.NewReader(result), &report); err == nil {
		t.Fatal("accepted unmatched tool result")
	}
}

func TestLiveWebSearch(t *testing.T) {
	provider := os.Getenv("DFX_LIVE_SEARCH")
	if provider == "" {
		t.Skip("set DFX_LIVE_SEARCH=codex or claude for a subscription web search")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	links, err := WebSearch(ctx, provider, "", SearchQuery{Query: "Find the official A Tour of Go programming language introduction", Allowed: []string{"go.dev"}})
	if err != nil || len(links) == 0 {
		t.Fatal(links, err)
	}
	t.Logf("%s returned %d sources, first %s", provider, len(links), links[0].URL)
}
