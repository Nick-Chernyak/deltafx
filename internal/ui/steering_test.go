package ui

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"deltafx/internal/images"
)

func TestSteeringShowsAppliedMessageAtItsJournalPosition(t *testing.T) {
	var sent, steered int
	pics := []images.Image{{Name: "before.png", Data: "1"}, {Name: "after.png", Data: "2"}}
	m := testUI(Actions{
		Send: func(id, text string, _ []images.Image) error {
			sent++
			return nil
		},
		Steer: func(id, text string, got []images.Image) error {
			steered++
			if id != "one" || text != "Use these screenshots" || !reflect.DeepEqual(got, pics) {
				t.Fatal(id, text, got)
			}
			return nil
		},
	})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 32})
	th := m.threads["one"]
	th.draft.insert("Read the project")
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	m.key(enter)
	th.draft.insert("Use these screenshots")
	th.pics = pics
	m.key(enter)
	if sent != 1 || steered != 1 || th.hasDraft() || len(th.entries) != 1 {
		t.Fatal("expected queued steering without optimistic echo")
	}
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "Enter steer") || !strings.Contains(view, "Queued (1)") || !strings.Contains(view, "Use these screenshots [2 image(s)]") {
		t.Fatal(view)
	}
	m.key(tea.KeyMsg{Type: tea.KeyTab})
	if strings.Contains(ansi.Strip(m.View()), "Queued (1)") {
		t.Fatal("queue visible in another tab")
	}
	m.record(Event{ChatID: "one", Kind: "tool", ToolID: "r", Status: "finished", Text: "read_file"})
	event := Event{ChatID: "one", Kind: "steer-applied", Text: "Use these screenshots  [2 image(s)]", MessageID: "3"}
	m.record(event)
	m.record(event)
	m.record(Event{ChatID: "one", Kind: "text", Text: "Here is the revised plan", MessageID: "4"})
	m.record(Event{ChatID: "one", Kind: "done"})
	if len(th.entries) != 4 || th.entries[1].Role != "tool" || th.entries[2].Message != (Message{"user", event.Text}) || th.entries[3].Role != "text" || len(th.steering) != 0 {
		t.Fatal(th.entries)
	}
	m.record(Event{ChatID: "one", Kind: "reset"})
	m.record(Event{ChatID: "one", Kind: "user", Text: event.Text, MessageID: "3"})
	if len(th.entries) != 1 || th.entries[0].Message != (Message{"user", event.Text}) {
		t.Fatal("incorrect replay", th.entries)
	}
}

func TestSteeringReturnsDraftsWithImagesInQueueOrderOnFailure(t *testing.T) {
	m := testUI(Actions{
		Send:  func(string, string, []images.Image) error { return nil },
		Steer: func(string, string, []images.Image) error { return nil },
	})
	th := m.threads["one"]
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	th.draft.insert("Initial request")
	m.key(enter)
	pics := []images.Image{{Name: "screen.png", Data: "original"}}
	th.pics = pics // Image-only follow-ups are valid.
	m.key(enter)
	th.draft.insert("Second follow-up")
	m.key(enter)
	th.draft.insert("Still typing")
	m.record(Event{ChatID: "one", Kind: "steer-returned"})
	m.record(Event{ChatID: "one", Kind: "steer-returned", Text: "Second follow-up"})
	m.record(Event{ChatID: "one", Kind: "done", Status: "failed"})
	if string(th.draft.text) != "Still typing" || len(th.waiting) != 3 || len(th.entries) != 1 || len(th.steering) != 0 {
		t.Fatal("lost draft or unsent input in history", th)
	}
	m.key(tea.KeyMsg{Type: tea.KeyCtrlR})
	if len(th.draft.text) != 0 || !reflect.DeepEqual(th.pics, pics) {
		t.Fatal("image names or data lost on cancellation", th.pics)
	}
	m.key(tea.KeyMsg{Type: tea.KeyCtrlR})
	if string(th.draft.text) != "Second follow-up" || len(th.pics) != 0 {
		t.Fatal(th.draft, th.pics)
	}
}

func TestSteeringAdmissionFailureAndCommandPriority(t *testing.T) {
	var steers, cancels int
	m := testUI(Actions{
		Send: func(string, string, []images.Image) error { return nil },
		Steer: func(string, string, []images.Image) error {
			steers++
			return errors.New("Turn already ended. Press Enter to send.")
		},
		Cancel: func(string) error { cancels++; return nil },
	})
	th := m.threads["one"]
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	m.record(Event{ChatID: "one", Kind: "busy"}) // /compact uses the same busy indicator.
	th.draft.insert("Keep this")
	m.key(enter)
	if steers != 0 || !strings.Contains(th.status, "Draft kept") || string(th.draft.text) != "Keep this" {
		t.Fatal(th.status, th.draft)
	}
	m.record(Event{ChatID: "one", Kind: "done"})
	m.key(enter)
	setDraft(th, "/details")
	m.key(enter)
	if m.dialog.kind != "tool-log" || steers != 0 {
		t.Fatal("slash command entered the steering queue")
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	setDraft(th, "Review this too")
	th.pics = []images.Image{{Name: "keep.png", Data: "data"}}
	m.key(enter)
	if steers != 1 || len(th.steering) != 0 || string(th.draft.text) != "Review this too" || len(th.pics) != 1 || !strings.Contains(th.status, "Press Enter") {
		t.Fatal(th.status, th.draft, th.pics)
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if cancels != 0 {
		t.Fatal("first Esc stopped the active turn")
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if cancels != 1 || !th.hasDraft() {
		t.Fatal("double Esc failed to stop turn or lost draft")
	}
}

func TestStopGestureExpiresAndCannotCarryAcrossInputOrTurns(t *testing.T) {
	count := 0
	m := testUI(Actions{Cancel: func(string) error { count++; return nil }})
	th := m.threads["one"]
	th.busy = true
	now := time.Now()
	m.clock = func() time.Time { return now }
	esc := tea.KeyMsg{Type: tea.KeyEsc}
	m.key(esc)
	old := m.stopGesture
	now = now.Add(time.Second + time.Millisecond)
	m.key(esc)
	m.update(old) // The first timer fired after a fresh press.
	if m.stopGesture.thread != th || count != 0 {
		t.Fatal("expired press cancelled or stale timer cleared the new gesture")
	}
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	m.key(esc)
	m.record(Event{ChatID: "one", Kind: "done"})
	m.record(Event{ChatID: "one", Kind: "busy"})
	m.key(esc)
	if count != 0 || !strings.Contains(ansi.Strip(m.View()), "Esc again") {
		t.Fatal("confirmation applied to the wrong turn or its hint is missing")
	}
	now = now.Add(time.Second)
	m.key(esc)
	if count != 1 {
		t.Fatal("active turn did not stop on confirmation")
	}
}

func TestIdleEscapeClearsOnlyTheShownDraftOnConfirmation(t *testing.T) {
	m := testUI(Actions{})
	th := m.threads["one"]
	th.draft.insert("not sent yet")
	th.pics = []images.Image{{Name: "draft.png"}}
	th.waiting = []savedDraft{{pics: []images.Image{{Name: "saved.png"}}}}
	now := time.Now()
	m.clock = func() time.Time { return now }
	esc := tea.KeyMsg{Type: tea.KeyEsc}
	m.key(esc)
	now = now.Add(501 * time.Millisecond)
	m.key(esc)
	if !th.hasDraft() || len(th.pics) != 1 {
		t.Fatal("an expired confirmation discarded a draft")
	}
	m.key(esc)
	if th.hasDraft() || len(th.waiting) != 1 || th.waiting[0].pics[0].Name != "saved.png" {
		t.Fatal("confirmation should clear only the visible draft and its attachments")
	}
}

func TestPromotedFollowupKeepsTheDraftAndRemainingQueue(t *testing.T) {
	m := testUI(Actions{Send: func(string, string, []images.Image) error { return nil }, Steer: func(string, string, []images.Image) error { return nil }})
	th := m.threads["one"]
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	for _, s := range []string{"initial", "screenshot", "and this"} {
		th.draft.insert(s)
		if s == "screenshot" {
			th.pics = []images.Image{{Name: "screen.png", Data: "c2NyZWVu"}}
		}
		m.key(enter)
	}
	th.draft.insert("still editing")
	m.record(Event{ChatID: "one", Kind: "reset"})
	m.record(Event{ChatID: "one", Kind: "ready"})
	m.record(Event{ChatID: "one", Kind: "steer-started", Text: "screenshot"})
	if !th.promptActive || string(th.draft.text) != "still editing" || len(th.steering) != 1 || len(th.entries) != 1 ||
		!strings.Contains(th.entries[0].Text, "screen.png") || th.sent.pics[0].Data != "c2NyZWVu" {
		t.Fatal("promoting the new turn lost its attachment, the next follow-up, or the composer")
	}
	m.record(Event{ChatID: "one", Kind: "steer-applied", Text: "and this", MessageID: "3"})
	m.record(Event{ChatID: "one", Kind: "done"})
	if len(th.steering) != 0 || string(th.draft.text) != "still editing" || len(th.waiting) != 0 {
		t.Fatal("queued input was returned as an unsent draft")
	}
}

func TestFailedTurnAfterAppliedSteeringOnlyRestoresUnsentFollowup(t *testing.T) {
	m := testUI(Actions{
		Send:  func(string, string, []images.Image) error { return nil },
		Steer: func(string, string, []images.Image) error { return nil },
	})
	th := m.threads["one"]
	send := func(text string) {
		th.draft.insert(text)
		m.key(tea.KeyMsg{Type: tea.KeyEnter})
	}
	send("Original")
	send("Already in journal")
	m.record(Event{ChatID: "one", Kind: "steer-applied", Text: "Already in journal", MessageID: "3"})
	send("Still pending")
	m.record(Event{ChatID: "one", Kind: "steer-returned", Text: "Still pending"})
	m.record(Event{ChatID: "one", Kind: "done", Status: "failed"})
	if string(th.draft.text) != "Still pending" || len(th.waiting) != 0 || th.promptActive {
		t.Fatal("returned draft lost or a committed prompt was offered again", th.draft, th.waiting)
	}
}
