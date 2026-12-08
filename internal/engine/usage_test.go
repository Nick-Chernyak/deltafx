package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestStatsNativeUsageGroupsModelStepsAndAuxiliaryCalls(t *testing.T) {
	first, second := 3, 5
	text := usageStats([]usageRecord{{Native: true, Steps: &first}, {Native: true, Steps: &second}, {Native: true}, {Purpose: "review"}})
	if !strings.Contains(text, "3 Claude results · 8 reported native steps · results missing step counts 1 · auxiliary calls 1") {
		t.Fatal(text)
	}
}

func TestUsageAcrossResumeAndFork(t *testing.T) {
	dir := testWorkspace(t)
	c := openTestChat(t, dir, "", nil)
	ctx := context.Background()
	step := 0
	c.complete = func(context.Context, conversation.Request, func(string)) (conversation.Reply, error) {
		step++
		n, zero := int64(100), int64(0)
		switch step {
		case 1:
			return conversation.Reply{Model: "example", Effort: "high", Usage: conversation.TokenUsage{Input: &n, CacheRead: &zero}, Text: "yes"}, nil
		case 2:
			return conversation.Reply{}, errors.New("offline")
		default:
			t.Fatal("unexpected provider attempt")
		}
		return conversation.Reply{}, nil
	}
	if err := c.Prompt(ctx, "one", nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Prompt(ctx, "two", nil); err == nil {
		t.Fatal("missing failure")
	}
	want := c.Stats()
	for _, part := range []string{"2 model calls", "input 100 (1/2 calls reported)", "output unknown", "Cache read 0 (1/2 calls reported)"} {
		if !strings.Contains(want, part) {
			t.Fatalf("missing %q in %s", part, want)
		}
	}
	id := c.ID
	c.Close()
	d := openTestChat(t, dir, id, nil)
	if len(d.j.Usage) != 2 || d.j.Usage[0].Effort != "high" || d.j.Usage[0].Purpose != "turn" || d.j.Usage[1].Outcome != "failed" || d.j.Usage[1].Input != nil {
		t.Fatal(d.j.Usage)
	}
	if !strings.Contains(d.Stats(), "input 100 (1/2 calls reported)") {
		t.Fatal(d.Stats())
	}
	fork, err := d.Fork()
	if err != nil {
		t.Fatal(err)
	}
	j, err := readJournal(fork.ID)
	if err != nil || len(j.Messages) == 0 || len(j.Usage) != 0 {
		t.Fatal("fork accounting", err)
	}
}
