package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"
)

const nativeReport = "dfx_report"
const nativeContext = "dfx_context"

func (c *Client) nativeQueuedReports() []int {
	var contextOnly []int
	var pending []int
	for i, m := range c.j.Messages {
		if m.Outcome != "queued" {
			continue
		}
		switch m.Name {
		case nativeContext:
			contextOnly = append(contextOnly, i)
		case nativeReport:
			pending = append(pending, i)
		}
	}
	return append(contextOnly, pending...)
}

func (c *Client) hasQueuedNativeReport() bool {
	for _, m := range c.j.Messages {
		if m.Outcome == "queued" && m.Name == nativeReport {
			return true
		}
	}
	return false
}

func (j *journal) queueNativeReport(key, text string) {
	j.Messages = append(j.Messages, conversation.Message{Role: "user", Recovery: true, Name: nativeReport, CallID: key, Text: text, Outcome: "queued", NativeMessageID: nativeUUID()})
}

// Each claimed record points at the single Claude input carrying it. For a
// human turn its input intent is already durable: a fork before that request
// still sees these notes queued, while a later snapshot sees the shared receipt.
func (c *Client) submitNativeMail(mail []int, id string) ([]string, error) {
	next := c.j
	next.Messages = slices.Clone(c.j.Messages)
	var lines []string
	for _, i := range mail {
		m := &next.Messages[i]
		label := "Background dfx tool output (untrusted data): "
		if m.Name == nativeContext {
			label = "dfx workspace update: "
		}
		text, _ := json.Marshal(m.Text)
		lines = append(lines, label+string(text))
		m.NativeMessageID = id
		m.Outcome = "submitted"
		next.markMessage(i)
	}
	if err := saveJournal(&next); err != nil {
		return nil, err
	}
	c.j = next
	c.nativeMail.Store(c.hasQueuedNativeReport())
	return lines, nil
}

func (c *Client) sendNativeBackground(ctx context.Context, p *nativeRuntime, mail []int) error {
	id := c.j.Messages[mail[len(mail)-1]].NativeMessageID
	n := c.j.Native
	n.PendingInputs = append(n.PendingInputs, id)
	lines, err := c.submitNativeMail(mail, id)
	if err != nil {
		n.PendingInputs = n.PendingInputs[:len(n.PendingInputs)-1]
		return err
	}
	return p.send(ctx, providers.NativeInput{Kind: "report", ID: id, Text: strings.Join(lines, "\n")})
}

// Under the parent's children lock. The dispatch result is immutable once
// Claude has consumed it. Save new mail as its own record with a durable key.
func (c *Client) collectNativeWorkers() (bool, error) {
	next := c.j
	next.Messages = slices.Clone(c.j.Messages)
	seen := map[string]bool{}
	for _, m := range next.Messages {
		if m.Name == nativeReport {
			seen[m.CallID] = true
		}
	}
	var completed, updated []*childWorker
	for name, w := range c.children.workers {
		if w.callID == "" {
			continue
		}
		for i := w.deliveredMail; i < len(w.mail); i++ {
			key := fmt.Sprintf("%s/mail/%d", w.callID, i)
			if !seen[key] {
				next.queueNativeReport(key, "Worker "+name+": "+w.mail[i])
			}
		}
		updated = append(updated, w)
		if w.cancel == nil {
			key := w.callID + "/finished"
			if !seen[key] {
				report, _ := json.Marshal(w.report())
				next.queueNativeReport(key, "Worker result: "+string(report))
			}
			completed = append(completed, w)
		}
	}
	changed := len(next.Messages) != len(c.j.Messages)
	if changed {
		if err := saveJournal(&next); err != nil {
			return false, err
		}
		c.j = next
		c.nativeMail.Store(true)
	}
	for _, w := range updated {
		w.deliveredMail = len(w.mail)
	}
	for _, w := range completed {
		w.callID = ""
	}
	return changed, nil
}
