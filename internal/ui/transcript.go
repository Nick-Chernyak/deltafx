package ui

import (
	"fmt"
	"slices"
)

func clearTranscriptRows(entries []entry) {
	for i := range entries {
		entries[i].cacheLines = nil
	}
}

func (m *Model) restyleTranscript() {
	m.transcriptCache = visibleTranscript{}
	for _, t := range m.threads {
		clearTranscriptRows(t.entries)
		if d := t.document; d != nil {
			// A terminal background change can select a different palette for the same theme.
			d.body.width = 0
		}
	}
	if s := m.selection; s != nil {
		// The live thread can change while the user is dragging.
		clearTranscriptRows(s.entries)
		s.lines = selectableRows(&thread{entries: s.entries}, s.width)
	}
}

func (e *entry) groupable() bool {
	if e.Role != "tool" || (e.status != "completed" && e.status != "finished") {
		return false
	}
	switch e.reviewStatus {
	case "checking", "held", "cached", "unavailable":
		return false
	}
	return true
}

// Only adjacent successful calls share a summary. User messages, assistant
// text and calls that still need attention remain in their original positions.
func (t *thread) blockStart(end int) int {
	start := end - 1
	if t.entries[start].groupable() {
		for start > 0 && t.entries[start-1].groupable() {
			start--
		}
	}
	return start
}

func (t *thread) toggleToolGroups() {
	var groups []int
	open := false
	for end := len(t.entries); end > 0; {
		start := t.blockStart(end)
		if end-start > 1 {
			groups = append(groups, start)
			open = open || !t.entries[start].groupOpen
		}
		end = start
	}
	for _, start := range groups {
		t.entries[start].groupOpen = open
	}
}

type transcriptBlock struct {
	start, end int
	rows       []string
}

func (t *thread) blockBefore(end, width int) transcriptBlock {
	start := t.blockStart(end)
	first := &t.entries[start]
	b := transcriptBlock{start: start, end: end}
	if end-start == 1 {
		b.rows = first.rows(width)
	} else {
		mark := uiLabel("▸")
		if first.groupOpen {
			mark = uiLabel("⌄")
		}
		duration := toolDuration(t.entries[start:end])
		b.rows = []string{crop(low.Render(fmt.Sprintf("  %s %d tool calls%s", mark, end-start, duration)), width)}
		if first.groupOpen {
			for i := start; i < end; i++ {
				b.rows = append(b.rows, "  "+t.entries[i].rows(width - 2)[0])
			}
		}
	}
	// Tool calls are consecutive lines, with breathing room before the reply.
	if first.Role == "tool" && end < len(t.entries) && t.entries[end].Role != "tool" {
		b.rows = append(slices.Clip(b.rows), "")
	}
	return b
}

// Keep the first visible entry and wrapped row under the reader when later
// output grows, completed tools fold together or the composer changes height.
// scroll is a distance from the bottom. A new distance means explicit input.
type transcriptAnchor struct {
	entry, row, scroll int
}

const (
	summaryRow = -1
	gapRow     = -2
)

func (b transcriptBlock) anchorAt(row, scroll int) transcriptAnchor {
	a := transcriptAnchor{entry: b.start, row: row, scroll: scroll}
	if b.end-b.start > 1 {
		a.entry = min(b.end-1, b.start+max(0, row-1))
		a.row = 0
		switch {
		case row == 0:
			a.row = summaryRow
		case b.rows[row] == "":
			a.entry, a.row = b.end-1, gapRow
		}
	}
	return a
}

func (b transcriptBlock) rowAt(a transcriptAnchor, open bool) int {
	if a.row == gapRow && b.rows[len(b.rows)-1] == "" {
		return len(b.rows) - 1
	}
	if b.end-b.start == 1 {
		return min(max(0, a.row), len(b.rows)-1)
	}
	if a.row < 0 || !open {
		return 0
	}
	return 1 + a.entry - b.start
}

// Follow mode only visits the tail needed to paint the viewport, regardless
// of the size of the saved conversation.
func history(t *thread, width, height int) []string {
	rows, _ := visibleHistory(t, width, height, 0)
	return rows
}

// Return the visible row of the requested completed call (or its summary)
// alongside the static rows, so a motion tick only repaints that one row.
func visibleHistory(t *thread, width, height, tool int) ([]string, int) {
	if height <= 0 {
		return nil, -1
	}
	anchored := t.scroll > 0 && t.scroll == t.anchor.scroll && t.anchor.entry < len(t.entries)
	var blocks []transcriptBlock
	count := 0
	for end := len(t.entries); end > 0 && (anchored || count < t.scroll+height); {
		b := t.blockBefore(end, width)
		blocks = append(blocks, b)
		count += len(b.rows)
		if anchored && b.start <= t.anchor.entry {
			row := b.rowAt(t.anchor, t.entries[b.start].groupOpen)
			t.scroll = max(0, count-row-height)
			anchored = false
		}
		end = b.start
	}
	t.scroll = min(t.scroll, max(0, count-height))
	skip := max(0, count-height-t.scroll)
	out := make([]string, 0, height)
	toolRow := -1
	for _, b := range slices.Backward(blocks) {
		if skip >= len(b.rows) {
			skip -= len(b.rows)
			continue
		}
		if len(out) == 0 {
			t.anchor = b.anchorAt(skip, t.scroll)
		}
		n := min(len(b.rows)-skip, height-len(out))
		if skip == 0 && b.start < tool && tool <= b.end {
			toolRow = len(out)
		}
		out = append(out, b.rows[skip:skip+n]...)
		skip = 0
		if len(out) == height {
			break
		}
	}
	return out, toolRow
}
