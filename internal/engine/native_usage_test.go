package engine

import (
	"context"
	"fmt"
	"testing"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"
)

func TestNativeUsageCoversCompactionResumeResetAndFork(t *testing.T) {
	dir := testWorkspace(t)
	c := Client{j: journal{Summary: Summary{ID: makeID(), Provider: "claude", Workspace: dir}, Version: 1, Native: newNativeSession()}}
	n := int64(0)
	rawMain := conversation.TokenUsage{Input: &n, CacheRead: &n, CacheWrite: &n, Output: &n}
	result := func(fresh, read, write, output int, compact bool) usageRecord {
		t.Helper()
		wire := fmt.Sprintf(`{"num_turns":0,"modelUsage":{"sonnet":{"inputTokens":%d,"cacheReadInputTokens":%d,"cacheCreationInputTokens":%d,"outputTokens":%d}}}`, fresh, read, write, output)
		e := providers.NativeEvent{Kind: "result", Raw: []byte(wire), Reply: conversation.Reply{Usage: rawMain}}
		if err := c.recordNativeEvent(t.Context(), &nativeTurnState{compacted: compact}, e, compact); err != nil {
			t.Fatal(err)
		}
		return c.j.Usage[len(c.j.Usage)-1]
	}
	// Numbers observed before and after the Claude 2.1.337 live compact.
	result(174, 2026989, 20441, 5094, false)
	got := result(2272, 2063700, 20574, 6594, true)
	if got.Input == nil || *got.Input != 2098+36711+133 || *got.CacheRead != 36711 || *got.Output != 1500 {
		t.Fatalf("missed compaction outside the main loop: %+v", got)
	}
	var err error
	c.j, err = readJournal(c.j.ID)
	if err != nil {
		t.Fatal(err)
	}
	got = result(2278, 2143149, 32972, 6977, false)
	if *got.Input != 6+79449+12398 || *got.Output != 383 {
		t.Fatal("resumed turn included earlier usage", got)
	}
	result(0, 0, 0, 0, false)
	if c.j.Native.UsageBaseline != nil {
		t.Fatal("a reset retained an unsafe baseline")
	}
	n = 2
	got = result(2280, 2143150, 32973, 6980, false)
	if *got.Input != 2 || *got.Output != 2 || !got.NativeMainLoopOnly {
		t.Fatal("restored counters counted pre-reset tokens again", got)
	}
	c.j.Native.LastMessageID = nativeUUID()
	err = c.j.forkNative(func(_ context.Context, _, _, _ string) (string, error) { return nativeUUID(), nil })
	if err != nil || c.j.Native.UsageBaseline != nil {
		t.Fatal("fork inherited the parent's accounting", err)
	}
	got = result(1200, 500000, 1000, 2000, true)
	if got.Input != nil || got.Output != nil {
		t.Fatal("first compact on a fork needs a baseline")
	}
	got = result(1201, 500010, 1001, 2001, false)
	if *got.Input != 12 || *got.Output != 1 {
		t.Fatal("fork did not start accumulating its own usage", got)
	}
}
