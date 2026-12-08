package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"
)

func TestNativeFileToolsFollowChatPermissions(t *testing.T) {
	dir := testWorkspace(t)
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	t.Setenv("HOME", t.TempDir())
	c, err := Open(t.Context(), "claude", dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	started := make(chan providers.NativeOptions, 1)
	c.nativeRun = func(_ context.Context, o providers.NativeOptions, in <-chan providers.NativeInput, _ func(providers.NativeEvent) error) error {
		started <- o
		for range in {
		}
		return nil
	}
	for _, mode := range []string{"auto", "always", "read-only", "ask"} {
		if _, err := c.Configure(t.Context(), "mode", mode); err != nil {
			t.Fatal(err)
		}
		p, err := c.openNative(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		o := <-started
		if !p.tools.known["dfx_help"] || !strings.Contains(o.Append, "mcp__dfx__dfx_help") {
			t.Fatalf("local manual unavailable in native %s", mode)
		}
		if o.AcceptEdits != (mode == "auto") {
			t.Fatalf("Claude edit permission mode disagrees with dfx mode %s", mode)
		}
		for _, name := range []string{"Edit", "Write"} {
			writable := mode != "read-only"
			if slices.Contains(o.Tools, name) != writable || slices.Contains(o.DisallowedTools, name) == writable {
				t.Fatalf("Claude %s availability disagrees with chat mode %s", name, mode)
			}
		}
		if p.tools.known["write_file"] || p.tools.known["edit_file"] {
			t.Fatal("duplicate file tools exposed through the dfx MCP server")
		}
	}
}

func TestNativeLongSessionSendsOnlyNewInput(t *testing.T) {
	dir := testWorkspace(t)
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	t.Setenv("HOME", t.TempDir())
	c, err := Open(t.Context(), "claude", dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { c.Close() }()
	calls := atomic.Int32{}
	processes := atomic.Int32{}
	run := func(ctx context.Context, o providers.NativeOptions, in <-chan providers.NativeInput, handle func(providers.NativeEvent) error) error {
		process := processes.Add(1)
		if (process > 1) != o.Resume {
			return errors.New("wrong resume mode")
		}
		if err := handle(providers.NativeEvent{Kind: "init", SessionID: o.SessionID}); err != nil {
			return err
		}
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case item, ok := <-in:
				if !ok {
					return nil
				}
				step := calls.Add(1)
				if item.Kind == "compact" {
					if item.Text != "keep the nonce" {
						return errors.New("lost compact focus")
					}
					if err := handle(providers.NativeEvent{Kind: "compact", MessageID: nativeUUID()}); err != nil {
						return err
					}
				} else {
					want := fmt.Sprintf("Only the new input %03d", step)
					if item.Text != want || len(item.Images) != 0 {
						return fmt.Errorf("step %d replayed unexpected input", step)
					}
					if err := handle(providers.NativeEvent{Kind: "user", MessageID: item.ID}); err != nil {
						return err
					}
					if err := handle(providers.NativeEvent{Kind: "assistant", MessageID: nativeUUID(), Text: strings.Repeat("historical-marker ", 150)}); err != nil {
						return err
					}
				}
				if err := handle(providers.NativeEvent{Kind: "result", Text: "done"}); err != nil {
					return err
				}
			}
		}
	}
	c.nativeRun = run
	id, session := c.ID, c.j.Native.SessionID
	for step := 1; step <= 101; step++ {
		if step == 51 {
			if _, err := c.Compact(t.Context(), "keep the nonce"); err != nil {
				t.Fatal(err)
			}
			c.Close()
			c, err = Open(t.Context(), "claude", dir, id, nil)
			if err != nil {
				t.Fatal(err)
			}
			if c.j.Native.SessionID != session || c.j.Native.CompactedThrough == 0 {
				t.Fatal("native compact boundary/session lost on restart")
			}
			c.nativeRun = run
			continue
		}
		if err := c.Prompt(t.Context(), fmt.Sprintf("Only the new input %03d", step), nil); err != nil {
			t.Fatal(err)
		}
	}
	if processes.Load() != 2 || calls.Load() != 101 || len(c.j.Native.PendingInputs) != 0 || c.j.Checkpoint != nil {
		t.Fatalf("unexpected runtime state: launches=%d inputs=%d pending=%d", processes.Load(), calls.Load(), len(c.j.Native.PendingInputs))
	}
}

func TestNativeLateCorrectionWaitsForItsResult(t *testing.T) {
	for _, wire := range []string{"list", "single", "replay"} {
		t.Run(wire, func(t *testing.T) {
			dir := testWorkspace(t)
			t.Setenv("DFX_CLAUDE_NATIVE", "1")
			t.Setenv("HOME", t.TempDir())
			c, err := Open(t.Context(), "claude", dir, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			q := &SteeringQueue{}
			c.nativeRun = func(ctx context.Context, o providers.NativeOptions, in <-chan providers.NativeInput, emit func(providers.NativeEvent) error) error {
				first := <-in
				user := func(id string) error { return emit(providers.NativeEvent{Kind: "user", MessageID: id}) }
				if err := user(first.ID); err != nil {
					return err
				}
				if err := q.Enqueue("stop editing; inspect only", nil); err != nil {
					return err
				}
				var correction providers.NativeInput
				select {
				case correction = <-in:
				case <-ctx.Done():
					return ctx.Err()
				}
				if correction.Kind != "steer" || correction.ID == first.ID {
					return errors.New("invalid steer receipt")
				}
				if wire != "replay" {
					// Even an acknowledged steer can be followed by the named
					// result from the interrupted generation.
					if err := user(correction.ID); err != nil {
						return err
					}
				}
				result := func(id string) error {
					var raw json.RawMessage
					switch wire {
					case "list":
						raw, _ = json.Marshal(map[string][]string{"user_message_uuids": {id}})
					case "single":
						raw, _ = json.Marshal(map[string]string{"user_message_uuid": id})
					}
					return emit(providers.NativeEvent{Kind: "result", Text: "finished", Raw: raw})
				}
				if err := result(first.ID); err != nil {
					return err
				}
				if wire == "replay" {
					if err := user(correction.ID); err != nil {
						return err
					}
				}
				if err := emit(providers.NativeEvent{Kind: "assistant", MessageID: nativeUUID(), Text: "inspection complete"}); err != nil {
					return err
				}
				if err := result(correction.ID); err != nil {
					return err
				}
				<-ctx.Done()
				return ctx.Err()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := c.PromptWithSteering(ctx, "edit this", nil, q); err != nil {
				t.Fatal(err)
			}
			msgs := c.j.Messages
			if len(msgs) != 3 || !msgs[1].Steering || msgs[2].Text != "inspection complete" || len(c.j.Native.PendingInputs) != 0 || len(c.j.Usage) != 2 {
				t.Fatal("late correction lost, duplicated, or completed by the previous result")
			}
		})
	}
}

func TestNativeSteerUpdatesPermissionReviewer(t *testing.T) {
	for _, worker := range []bool{false, true} {
		dir := testWorkspace(t)
		t.Setenv("DFX_CLAUDE_NATIVE", "1")
		c, err := Open(t.Context(), "claude", dir, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		if worker {
			c.owner = &Client{}
			ctx = c.owner.startReviewTurn(ctx, "root instructions")
		}
		ctx = c.startReviewTurn(ctx, "original")
		q := NewSteeringQueue([]Followup{{Text: "no file writes"}})
		next, id, err := c.nativeSteer(ctx, &nativeRuntime{in: make(chan providers.NativeInput, 1)}, q)
		c.Close()
		if err != nil || id == "" {
			t.Fatal(id, err)
		}
		prev, changed := c.reviewTurn(ctx), c.reviewTurn(next)
		if prev == changed || strings.Contains(prev.user+prev.worker, "no file writes") {
			t.Fatal("mutated the previous review context")
		}
		if worker {
			if changed.user != "root instructions" || !strings.Contains(changed.worker, "no file writes") {
				t.Fatal("worker assignment update lost")
			}
		} else if !strings.Contains(changed.user, "no file writes") {
			t.Fatal("human follow-up lost")
		}
	}
}

func TestNativeSteeringUsesOnePromptAndPreservesShell(t *testing.T) {
	dir := testWorkspace(t)
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	t.Setenv("HOME", t.TempDir())
	c, err := Open(t.Context(), "claude", dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	q := &SteeringQueue{}
	c.nativeRun = func(ctx context.Context, o providers.NativeOptions, in <-chan providers.NativeInput, emit func(providers.NativeEvent) error) error {
		first := <-in
		if err := emit(providers.NativeEvent{Kind: "user", MessageID: first.ID}); err != nil {
			return err
		}
		if err := q.Enqueue("use the other file", nil); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case correction := <-in:
			if correction.Kind != "steer" || correction.Text != "use the other file" {
				return errors.New("incorrect steering delivery")
			}
			if err := emit(providers.NativeEvent{Kind: "user", MessageID: correction.ID}); err != nil {
				return err
			}
		}
		if err := emit(providers.NativeEvent{Kind: "result", Text: "done"}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-in:
			return nil
		}
	}
	if err := c.PromptWithSteering(t.Context(), "start", nil, q); err != nil {
		t.Fatal(err)
	}
	if len(c.j.Messages) != 2 || !c.j.Messages[1].Steering || len(c.j.Native.PendingInputs) != 0 {
		t.Fatal("steering receipt missing")
	}
}

func TestNativeWorkerReportStoredOnceAcrossRestore(t *testing.T) {
	dir := testWorkspace(t)
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	c, err := Open(t.Context(), "claude", dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	first := conversation.Message{Role: "tool", CallID: "launch", Name: "subagent", Text: "started"}
	if err := c.add(first); err != nil {
		t.Fatal(err)
	}
	w := &childWorker{name: "tester", id: makeID(), callID: first.CallID, status: "done", mail: []string{"interim"}, result: "finished"}
	c.children.workers[w.name] = w
	if _, err := c.collectReports(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.callID, w.deliveredMail = first.CallID, 0
	if _, err := c.collectReports(t.Context()); err != nil {
		t.Fatal(err)
	}
	if c.j.Messages[0].Text != "started" || len(c.nativeQueuedReports()) != 2 {
		t.Fatal("worker report rewrote or duplicated a delivered result")
	}
}
