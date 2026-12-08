package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"deltafx/internal/conversation"
)

func TestNativeForkRetainsCursorWithoutCopyingDeliveryState(t *testing.T) {
	dir := testWorkspace(t)
	parent := newNativeSession()
	parent.Started = true
	parent.LastMessageID = nativeUUID()
	parent.PendingInputs = []string{nativeUUID()}
	parent.CompactedThrough = 1
	j := journal{Summary: Summary{Workspace: dir}, Native: parent, Messages: []conversation.Message{{Role: "user", Text: "retained"}}}
	branchID := nativeUUID()
	wantParent := parent.SessionID
	fork := func(_ context.Context, workspace, source, cursor string) (string, error) {
		if workspace != dir || source != wantParent || cursor != parent.LastMessageID {
			t.Fatalf("wrong fork coordinates: %q, %q, %q", workspace, source, cursor)
		}
		return branchID, nil
	}
	if err := j.forkNative(fork); err != nil {
		t.Fatal(err)
	}
	if j.Native.SessionID != branchID || !j.Native.Started || len(j.Native.PendingInputs) != 0 || j.Native.CompactedThrough != 1 {
		t.Fatalf("incorrect branch state: %+v", j.Native)
	}
	// Refork before sending another prompt using the child as provider source.
	wantParent = branchID
	branchID = nativeUUID()
	if err := j.forkNative(fork); err != nil {
		t.Fatal(err)
	}
	if j.Native.SessionID != branchID {
		t.Fatalf("new child session %q, want %q", j.Native.SessionID, branchID)
	}
	missing := errors.New("source transcript expired")
	saved := j.Native
	if err := j.forkNative(func(context.Context, string, string, string) (string, error) { return "", missing }); !errors.Is(err, missing) || j.Native != saved {
		t.Fatal("absent provider transcript must leave the branch unchanged", err)
	}
}

func TestNativeForkBeforeFirstUserNeverStartsClaude(t *testing.T) {
	dir := testWorkspace(t)
	source := journal{Summary: Summary{ID: makeID(), Provider: "claude", Workspace: dir, Title: "first"}, Version: 1, Native: newNativeSession()}
	if err := saveJournal(&source); err != nil {
		t.Fatal(err)
	}
	id := nativeUUID()
	source.Native.Started, source.Native.LastMessageID = true, id
	source.Messages = []conversation.Message{{Role: "user", Text: "editable first", NativeMessageID: id}}
	if err := saveJournal(&source); err != nil {
		t.Fatal(err)
	}
	fork, ask, err := ForkBefore(source.ID, dir, "claude", 0, nil)
	if err != nil || ask {
		t.Fatal(fork, ask, err)
	}
	dest, err := readJournal(fork.ID)
	if err != nil || dest.Native == nil || dest.Native.Started || dest.Native.SessionID == source.Native.SessionID || len(dest.Messages) != 0 {
		t.Fatal(dest.Native, err)
	}
	c := Client{ID: fork.ID, j: dest}
	inputs, err := c.RecoverInputs()
	if err != nil || len(inputs) != 1 || inputs[0].Text != "editable first" {
		t.Fatal(inputs, err)
	}
}

func TestCopiedNativeHistoryBindsEveryCursorToTheChild(t *testing.T) {
	dir := testWorkspace(t)
	parent := journal{Summary: Summary{ID: makeID(), Provider: "claude", Workspace: dir}, Version: 1, Native: newNativeSession()}
	first, answer, second := nativeUUID(), nativeUUID(), nativeUUID()
	for _, m := range []conversation.Message{
		{Role: "user", Text: "one", NativeMessageID: first},
		{Role: "assistant", Text: "done", NativeMessageID: answer},
		{Role: "user", Text: "two", NativeBefore: answer, NativeMessageID: second},
	} {
		parent.Messages = append(parent.Messages, m)
		parent.Native.Started, parent.Native.LastMessageID = true, m.NativeMessageID
		parent.Native.PendingInputs = []string{m.NativeMessageID}
		if err := saveJournal(&parent); err != nil {
			t.Fatal(err)
		}
	}
	child := parent
	child.ID, child.Native = makeID(), newNativeSession()
	child.Native.Started, child.Native.LastMessageID = true, second
	cursor, err := copyForkEvents(parent, &child, nil)
	if err != nil {
		t.Fatal(err)
	}
	child.cursor = cursor
	if err := saveJournal(&child); err != nil {
		t.Fatal(err)
	}
	prefix, _, err := forkPrefix(child.ID, 2, time.Time{})
	if err != nil || len(prefix.Messages) != 2 || prefix.Native.SessionID != child.Native.SessionID || len(prefix.Native.PendingInputs) != 0 {
		t.Fatal("inherited fork history points outside child", prefix.Native, err)
	}
	selected, err := readJournal(child.ID)
	if err != nil || selected.Messages[2].NativeBefore != answer {
		t.Fatal("lost inherited fork boundary", err)
	}
}

func TestNativeIncompleteBatchForkEndsBeforeAssistantToolUUID(t *testing.T) {
	dir := testWorkspace(t)
	user, proposal := nativeUUID(), nativeUUID()
	j := journal{Summary: Summary{ID: makeID(), Provider: "claude", Workspace: dir}, Version: 1, Native: newNativeSession()}
	// A single Claude assistant message can display text and request MCP
	// execution. Dfx journals the admitted MCP call separately.
	for _, m := range []conversation.Message{
		{Role: "user", Text: "do the work", NativeMessageID: user},
		{Role: "assistant", Text: "I will edit", NativeMessageID: proposal},
		{Role: "assistant", Calls: []conversation.Call{{ID: "tool-1", Name: "edit_file"}}},
	} {
		j.Messages = append(j.Messages, m)
		if m.NativeMessageID != "" {
			j.Native.LastMessageID = m.NativeMessageID
		}
		if err := saveJournal(&j); err != nil {
			t.Fatal(err)
		}
	}
	start := incompleteToolBatch(j.Messages)
	if start != 2 {
		t.Fatal(start)
	}
	prefix, err := nativePrefixBeforeBatch(j, start)
	if err != nil || len(prefix.Messages) != 1 || prefix.Native.LastMessageID != user {
		t.Fatal(prefix.Native, len(prefix.Messages), err)
	}
	j.Native.PendingInputs = []string{user}
	if _, err := nativePrefixBeforeBatch(j, start); err == nil {
		t.Fatal("an unacknowledged user input cannot anchor a native fork")
	}
	if err := j.forkNative(func(context.Context, string, string, string) (string, error) {
		t.Fatal("unacknowledged input reached provider fork")
		return "", nil
	}); err == nil {
		t.Fatal("unconfirmed input was copied")
	}
}

func TestNativeArchiveBoundaryReleasesScopedRulesAndExposesRecall(t *testing.T) {
	source := journal{Summary: Summary{ID: makeID(), Workspace: testWorkspace(t), Provider: "claude"}, Version: 1, Native: newNativeSession()}
	source.Messages = []conversation.Message{
		{Role: "user", Text: "remember aardvark", NativeMessageID: nativeUUID()},
		{Role: "tool", Text: "ok", ScopedRules: []conversation.ScopedRule{{Scope: "pkg", Body: "Run the checks."}}},
		{Role: "user", Text: "later", NativeBefore: nativeUUID()},
	}
	source.Native.CompactedThrough = 2
	if err := saveJournal(&source); err != nil {
		t.Fatal(err)
	}
	got, err := readJournal(source.ID)
	if err != nil || got.Native == nil || got.Native.CompactedThrough != 2 || got.Messages[2].NativeBefore != source.Messages[2].NativeBefore || got.Messages[0].NativeMessageID != source.Messages[0].NativeMessageID {
		t.Fatal("journal lost a native receipt", err)
	}
	if newScopedBatch(&got).delivered["pkg"] || !got.needsRecall() {
		t.Fatal("old scope should be redelivered and old turns available for lookup")
	}
	result, err := got.recall([]byte(`{"search":["aardvark"]}`))
	if err != nil || !strings.Contains(result, "remember aardvark") {
		t.Fatal(result, err)
	}
}
