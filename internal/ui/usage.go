package ui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"deltafx/internal/engine"
	"deltafx/internal/providers"
)

type UsageReport struct {
	Chat      engine.ChatUsage
	Account   providers.ClaudeAccountUsage
	FetchedAt time.Time
}

type usagePage struct {
	chat   string
	cancel context.CancelFunc
	report UsageReport
	loaded bool
	err    error
}

type usageLoaded struct {
	chat   string
	serial int
	report UsageReport
	err    error
}

func (m *Model) loadUsage() tea.Cmd {
	p := &m.dialog.usage
	if p.cancel != nil {
		return nil
	}
	if m.act.Usage == nil {
		p.err = errors.New("Usage is unavailable.")
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	read, chat, serial := m.act.Usage, p.chat, m.dialog.serial
	return func() tea.Msg {
		defer cancel()
		report, err := read(ctx, chat)
		return usageLoaded{chat, serial, report, err}
	}
}

func (m *Model) receiveUsage(v usageLoaded) {
	d := &m.dialog
	if d.kind != "usage" || d.serial != v.serial || d.usage.chat != v.chat {
		return
	}
	d.usage.report, d.usage.err = v.report, v.err
	d.usage.cancel, d.usage.loaded = nil, true
}

func (m *Model) closeUsage() {
	if cancel := m.dialog.usage.cancel; cancel != nil {
		cancel()
	}
	m.dialog = dialog{}
}

func (m *Model) usageKey(k tea.KeyMsg) tea.Cmd {
	d := &m.dialog
	step := max(1, m.height-transcriptTop-4)
	switch k.String() {
	case "esc", "q":
		m.closeUsage()
	case "r", "R":
		return m.loadUsage()
	case "down", "j":
		d.scroll++
	case "up", "k":
		d.scroll = max(0, d.scroll-1)
	case "pgdown":
		d.scroll += step
	case "pgup":
		d.scroll = max(0, d.scroll-step)
	case "home":
		d.scroll = 0
	case "end":
		d.scroll = 1 << 29
	}
	return nil
}

func (m *Model) usagePanel() []string {
	p := &m.dialog.usage
	w := max(1, min(76, m.width-4))
	title := mint.Bold(true).Render("Usage")
	var body []string
	stamp := ""
	switch {
	case p.cancel != nil && !p.loaded:
		stamp = "Loading…"
	case p.cancel != nil:
		stamp = "Refreshing…"
	case !p.report.FetchedAt.IsZero():
		stamp = "Checked " + p.report.FetchedAt.Local().Format("15:04")
	}
	if p.err != nil {
		for msg := range strings.SplitSeq(plain(p.err.Error()), "\n") {
			body = append(body, alert.Render(msg))
		}
		body = append(body, "")
	}
	if p.loaded {
		if c := activeChat(m.workspace()); c != nil && c.Provider == "claude" {
			body = append(body, usageAccountRows(p.report.Account, w)...)
			body = append(body, "")
		}
		body = append(body, usageChatRows(p.report.Chat, w)...)
	}
	var content []string
	for _, row := range body {
		content = append(content, strings.Split(ansi.Wrap(row, w, ""), "\n")...)
	}
	capacity := max(1, m.height-transcriptTop-4)
	end := max(0, len(content)-capacity)
	start := min(m.dialog.scroll, end)
	m.dialog.scroll = start
	rows := []string{"  " + padBetween(title, low.Render(stamp), w), ""}
	for _, row := range content[start:min(len(content), start+capacity)] {
		rows = append(rows, "  "+row)
	}
	for len(rows) < capacity+2 {
		rows = append(rows, "")
	}
	hint := "R refresh   Esc back"
	if end > 0 {
		if w >= 32 {
			hint = uiLabel("↑↓ scroll   ") + hint
		} else {
			hint = uiLabel("↑↓  R refresh  Esc")
		}
		if w >= 48 {
			position := fmt.Sprintf(uiLabel("%d–%d / %d"), start+1, start+capacity, len(content))
			hint = padBetween(hint, position, w)
		}
	}
	return append(rows, "  "+low.Render(hint))
}

func usageAccountRows(a providers.ClaudeAccountUsage, width int) []string {
	title := bold.Render("Claude account")
	if a.Plan != "" {
		title += low.Render(uiLabel(" · ") + line(a.Plan))
	}
	rows := []string{title}
	switch {
	case !a.Available:
		return append(rows, low.Render("Account limits unavailable."))
	case len(a.Windows) == 0:
		rows = append(rows, low.Render("No usage windows reported."))
	}
	for _, window := range a.Windows {
		label := line(window.Label)
		percent := window.Percent
		if percent == nil || math.IsNaN(*percent) || math.IsInf(*percent, 0) {
			rows = append(rows, label+low.Render(uiLabel(" · usage unknown")))
		} else {
			// A fixed upper bound keeps bars comparable on wide terminals.
			n := min(16, max(4, width/4))
			meter := usageMeter(*percent, n) + " " + usagePercent(*percent) + " used"
			if ansi.StringWidth(label)+ansi.StringWidth(meter)+2 > width {
				rows = append(rows, label, meter)
			} else {
				rows = append(rows, padBetween(label, meter, width))
			}
		}
		reset := "Reset time unknown"
		if at := window.ResetsAt; !at.IsZero() {
			reset = "Resets " + at.Local().Format("Mon, 02 Jan 15:04 MST")
		}
		rows = append(rows, low.Render(reset))
	}
	if e := a.Extra; e != nil {
		rows = append(rows, usageExtraRow(e))
	}
	return rows
}

func usagePercent(p float64) string {
	if p > 0 && p < 0.1 {
		return "<0.1%"
	}
	if p > 99.9 && p < 100 {
		return ">99.9%"
	}
	return strings.TrimSuffix(strconv.FormatFloat(p, 'f', 1, 64), ".0") + "%"
}

func usageMeter(p float64, width int) string {
	n := int(math.Round(math.Max(0, math.Min(100, p)) * float64(width) / 100))
	fill, track := "━", uiLabel("─")
	if asciiMarkers {
		fill = "#"
	}
	color := mint
	if p >= 90 {
		color = alert
	}
	return color.Render(strings.Repeat(fill, n)) + rule.Render(strings.Repeat(track, width-n))
}

func usageExtraRow(e *providers.ClaudeExtraUsage) string {
	if !e.Enabled {
		return "Extra usage" + low.Render(uiLabel(" · off"))
	}
	values := []string{"on"}
	if e.Percent != nil {
		values = append(values, usagePercent(*e.Percent)+" used")
	}
	amount := func(v *int64) string {
		if v == nil || *v < 0 || e.Currency == "" {
			return ""
		}
		currency := line(e.Currency)
		digits := -1
		if e.DecimalPlaces != nil {
			digits = *e.DecimalPlaces
		} else if currency == "USD" || currency == "EUR" || currency == "GBP" {
			digits = 2
		}
		if digits < 0 || digits > 10 {
			return fmt.Sprintf("%d %s minor units", *v, currency)
		}
		s := fmt.Sprintf("%0*d", digits+1, *v)
		if digits > 0 {
			s = s[:len(s)-digits] + "." + s[len(s)-digits:]
		}
		return currency + " " + s
	}
	if used := amount(e.Used); used != "" {
		values = append(values, used+" spent")
	}
	if limit := amount(e.Limit); limit != "" {
		values = append(values, limit+" limit")
	}
	return "Extra usage" + low.Render(uiLabel(" · ")+strings.Join(values, uiLabel(" · ")))
}

func usageChatRows(c engine.ChatUsage, width int) []string {
	title := bold.Render("This chat")
	if c.Model != "" {
		title += low.Render(uiLabel(" · ") + line(c.Model))
	}
	rows := []string{title}
	if c.Provider == "" {
		return append(rows, low.Render("Chat usage unavailable."))
	}
	if c.Records == 0 {
		rows = append(rows, low.Render("No model usage recorded yet."))
	} else {
		// Cache reads and writes are included in input; reasoning is part of output.
		partial := false
		for _, metric := range []struct {
			name  string
			count engine.UsageCount
		}{
			{"Input tokens", c.Input}, {"  Cache read", c.CacheRead}, {"  Cache write", c.CacheWrite},
			{"Output tokens", c.Output}, {"  Reasoning", c.Reasoning},
		} {
			value := "unknown"
			if metric.count.Reports > 0 {
				value = usageNumber(metric.count.Total)
				if metric.count.Reports < c.Records {
					value += fmt.Sprintf(" (%d/%d)", metric.count.Reports, c.Records)
					partial = true
				}
			}
			rows = append(rows, usageMetric(metric.name, value, width))
		}
		if partial {
			rows = append(rows, low.Render("Fractions show records reporting that count."))
		}
		if c.NativeResults > 0 {
			rows = append(rows, usageMetric("Claude results", strconv.Itoa(c.NativeResults), width))
			steps := strconv.Itoa(c.NativeSteps)
			if c.MissingSteps == c.NativeResults {
				steps = "unknown"
			} else if c.MissingSteps > 0 {
				steps += fmt.Sprintf(" (%d/%d results)", c.NativeResults-c.MissingSteps, c.NativeResults)
			}
			rows = append(rows, usageMetric("Native steps", steps, width))
		}
		if c.Calls > 0 || c.NativeResults == 0 {
			label := "Provider calls"
			if c.NativeResults > 0 {
				label = "Other provider calls"
			}
			rows = append(rows, usageMetric(label, strconv.Itoa(c.Calls), width))
		}
		if c.ReviewCalls > 0 {
			rows = append(rows, usageMetric("  Risk reviews", strconv.Itoa(c.ReviewCalls), width))
		}
		if c.MainLoopOnly > 0 {
			rows = append(rows, low.Render(fmt.Sprintf("Main-loop usage only for %d Claude result(s).", c.MainLoopOnly)))
		}
	}
	if c.NativeSessionID != "" {
		rows = append(rows, low.Render("Claude session "+line(c.NativeSessionID)))
	} else if c.Native {
		rows = append(rows, low.Render("No linked Claude session yet."))
	}
	return rows
}

func usageMetric(name, value string, width int) string {
	if ansi.StringWidth(name)+len(value)+1 > width {
		return name + " " + value
	}
	return padBetween(low.Render(name), value, width)
}

func usageNumber(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
