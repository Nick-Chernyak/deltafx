package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"deltafx/internal/engine"
	"deltafx/internal/providers"
)

func TestUsageCommandShowsAccountAndLinkedChatDuringTurn(t *testing.T) {
	zero := 0.0
	reset := time.Date(2026, 12, 8, 18, 30, 0, 0, time.UTC)
	report := UsageReport{
		Chat: engine.ChatUsage{
			Provider: "claude", Model: "opus", NativeSessionID: "linked-session",
			Records: 2, NativeResults: 1, NativeSteps: 3, Calls: 1, ReviewCalls: 1,
			Input: engine.UsageCount{Total: 12345, Reports: 2}, CacheRead: engine.UsageCount{Reports: 1},
		},
		Account: providers.ClaudeAccountUsage{Plan: "Max", Available: true, Windows: []providers.ClaudeUsageWindow{
			{Label: "Five hours", Percent: &zero, ResetsAt: reset},
			{Label: "Weekly", Percent: nil},
		}},
	}
	m := testUI(Actions{Usage: func(ctx context.Context, id string) (UsageReport, error) {
		if ctx.Err() != nil || id != "one" {
			t.Fatalf("wrong usage request: %v, %q", ctx.Err(), id)
		}
		return report, nil
	}})
	m.update(tea.WindowSizeMsg{Width: 100, Height: 34})
	th := m.threads["one"]
	th.busy, th.promptActive = true, true
	setDraft(th, "/usage")
	cmd := m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || !strings.Contains(m.View(), "Loading") || len(th.steering) != 0 {
		t.Fatal("slash command did not open a local loading panel")
	}
	if m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")}) != nil {
		t.Fatal("started a second request while loading")
	}
	m.update(cmd())
	view := ansi.Strip(m.View())
	for _, want := range []string{"Claude account", "Max", "Five hours", "0%", reset.Local().Format("Mon, 02 Jan 15:04 MST"), "Weekly", "usage unknown", "This chat", "12,345", "0 (1/2)", "Output tokens", "unknown", "Native steps", "Risk reviews", "linked-session"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q:\n%s", want, view)
		}
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if !th.busy || m.dialog.kind != "" || !m.stopGesture.until.IsZero() {
		t.Fatal("closing usage affected the running turn")
	}
}

func TestUsageRefreshAndLateResults(t *testing.T) {
	n := 0
	m := testUI(Actions{Usage: func(ctx context.Context, id string) (UsageReport, error) {
		n++
		if n == 1 {
			return UsageReport{Chat: engine.ChatUsage{Provider: "claude"}, Account: providers.ClaudeAccountUsage{Available: true}}, nil
		}
		if ctx.Err() != nil {
			return UsageReport{}, ctx.Err()
		}
		return UsageReport{Chat: engine.ChatUsage{Provider: "claude"}}, errors.New("Account service is offline")
	}})
	open := func() tea.Cmd {
		setDraft(m.threads[activeChat(m.workspace()).ID], "/usage")
		return m.key(tea.KeyMsg{Type: tea.KeyEnter})
	}
	m.update(open()())
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "No usage windows reported") || !strings.Contains(view, "No model usage recorded") {
		t.Fatal(view)
	}
	refresh := m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	if !strings.Contains(m.View(), "Refreshing") || !strings.Contains(m.View(), "No model usage recorded") {
		t.Fatal("refresh hid cached snapshot")
	}
	m.update(refresh())
	view = ansi.Strip(m.View())
	if !strings.Contains(view, "Account service is offline") || !strings.Contains(view, "No model usage recorded") || strings.Contains(view, "No usage windows reported") {
		t.Fatal(view)
	}
	delayed := m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	reopen := open()
	late := delayed().(usageLoaded)
	if !errors.Is(late.err, context.Canceled) {
		t.Fatal("closing the panel kept its outstanding request alive")
	}
	m.update(late)
	if !strings.Contains(m.View(), "Loading") {
		t.Fatal("reopened panel consumed previous request")
	}
	switchTo := m.state
	switchTo.Workspaces[0].ActiveChat = "two"
	m.apply(switchTo)
	if m.dialog.kind != "" {
		t.Fatal("changed chat kept the previous usage panel open")
	}
	current := open()
	m.update(reopen())
	m.update(current())
	if strings.Contains(m.View(), "Claude account") {
		t.Fatal("displayed Claude account limits for a Codex tab")
	}
}

func TestUsageScrollAndResize(t *testing.T) {
	percent := 100.0
	m := testUI(Actions{Usage: func(context.Context, string) (UsageReport, error) {
		return UsageReport{
			Chat: engine.ChatUsage{Provider: "claude", NativeSessionID: "last-line"},
			Account: providers.ClaudeAccountUsage{Available: true, Windows: []providers.ClaudeUsageWindow{
				{Label: "All models (weekly)", Percent: &percent}, {Label: "Weekly Sonnet", Percent: &percent},
			}},
		}, nil
	}})
	m.update(tea.WindowSizeMsg{Width: 22, Height: 12})
	setDraft(m.threads["one"], "/usage")
	m.update(m.key(tea.KeyMsg{Type: tea.KeyEnter})())
	first := ansi.Strip(m.View())
	if strings.Contains(first, "last-line") {
		t.Fatal("test should overflow the short terminal")
	}
	m.key(tea.KeyMsg{Type: tea.KeyEnd})
	last := ansi.Strip(m.View())
	if !strings.Contains(last, "last-line") || !strings.Contains(last, "Esc") {
		t.Fatal(last)
	}
	for _, row := range strings.Split(last, "\n") {
		if ansi.StringWidth(row) > 22 {
			t.Fatalf("row exceeds terminal width: %q", row)
		}
	}
	m.update(tea.WindowSizeMsg{Width: 80, Height: 32})
	full := ansi.Strip(m.View())
	if !strings.Contains(full, "All models (weekly)") || !strings.Contains(full, "100%") || !strings.Contains(full, "last-line") || m.dialog.scroll != 0 {
		t.Fatal(full)
	}
}

func TestUsageExtraSpendingUnitsAndMissingCurrency(t *testing.T) {
	used, limit, digits := int64(7), int64(10000), 3
	extra := &providers.ClaudeExtraUsage{Enabled: true, Currency: "KWD", Used: &used, Limit: &limit, DecimalPlaces: &digits}
	row := ansi.Strip(usageExtraRow(extra))
	if !strings.Contains(row, "KWD 0.007 spent") || !strings.Contains(row, "KWD 10.000 limit") {
		t.Fatal(row)
	}
	extra.Currency = ""
	if row := ansi.Strip(usageExtraRow(extra)); strings.Contains(row, "spent") || strings.Contains(row, "limit") {
		t.Fatalf("displayed an amount with unknown units: %s", row)
	}
}
