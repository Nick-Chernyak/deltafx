package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"deltafx/internal/conversation"
	"deltafx/internal/terminal"
)

type monitorReport struct{ callID, text string }

// Compaction may already have summarized the dispatch whose tool result is
// being extended. Keep its saved handle visible in the model's checkpoint.
func (j *journal) markReport(i int) {
	j.markMessage(i)
	cp := j.savedCheckpoint()
	if i < cp.Through {
		note := fmt.Sprintf("\nNew background output is available via read_tool_result, handle T%d.", i+1)
		if !strings.Contains(cp.Notes, note) {
			cp.Notes += note
			j.Checkpoint = &cp
		}
	}
}

type monitorGroup struct {
	set     terminal.Set
	wg      sync.WaitGroup
	mu      sync.Mutex
	pending []monitorReport
	active  int
	cancel  context.CancelFunc
	ctx     context.Context
}

func monitorTool() conversation.Tool {
	return tool("monitor", "Watch a long-running PowerShell command. Start a monitor for CI, logs, deploys or health checks. New output is reported automatically in the chat, at most once per 10 seconds. A one-shot command belongs to shell. Monitors end when the chat closes.", map[string]string{"action": "string", "label": "string", "command": "string", "id": "string"}, "action")
}
func (c *Client) runMonitor(ctx context.Context, call conversation.Call) (string, error) {
	var a struct{ Action, Label, ID, Command string }
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
		return "", err
	}
	g := &c.monitors
	switch a.Action {
	case "list":
		rows := g.set.List()
		if len(rows) == 0 {
			return "No active monitors.", nil
		}
		return strings.Join(rows, "\n"), nil
	case "stop":
		_, err := g.set.Stop(ctx, a.ID)
		return "Stopped monitor " + a.ID, err
	case "start":
	default:
		return "", errors.New("monitor action must be start, list or stop")
	}
	if a.Label == "" {
		a.Label = clampText(strings.Join(strings.Fields(a.Command), " "), 48)
	}
	r, err := g.set.Run(ctx, c.j.Workspace, a.Command, false, false, 2*time.Second, 0, nil)
	if err != nil {
		return "", err
	}
	if r.Done {
		return "Command finished.\n" + r.Output, r.Err
	}
	if g.cancel == nil {
		g.ctx, g.cancel = context.WithCancel(context.Background())
	}
	runCtx := g.ctx
	g.wg.Add(1)
	g.mu.Lock()
	g.active++
	g.mu.Unlock()
	go func() {
		defer g.wg.Done()
		defer func() {
			g.mu.Lock()
			g.active--
			g.mu.Unlock()
			c.emit(Event{Kind: "report-ready"})
		}()
		for runCtx.Err() == nil {
			note, err := g.set.Interact(runCtx, r.ID, "", 10*time.Second, nil)
			if err != nil {
				return
			}
			if strings.TrimSpace(note.Output) != "" || note.Done {
				text := fmt.Sprintf("%s · %s", a.Label, strings.TrimSpace(note.Output))
				if note.Done {
					if note.Err != nil {
						text += " [ended: " + note.Err.Error() + "]"
					} else {
						text += " [finished]"
					}
				}
				text = clampText(text, 4096)
				g.mu.Lock()
				g.pending = append(g.pending, monitorReport{call.ID, text})
				if len(g.pending) > 48 {
					g.pending = g.pending[len(g.pending)-48:]
				}
				g.mu.Unlock()
				c.emit(Event{Kind: "notice", Text: text})
				c.emit(Event{Kind: "report-ready"})
			}
			if note.Done {
				return
			}
		}
	}()
	return "Monitoring " + a.Label + " · " + r.ID + "\n" + r.Output, nil
}
func (c *Client) collectMonitorReports() error {
	g := &c.monitors
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.pending) == 0 {
		return nil
	}
	next := c.j
	next.Messages = append([]conversation.Message(nil), c.j.Messages...)
	for _, r := range g.pending {
		if next.Native != nil {
			next.queueNativeReport(r.callID+"/"+nativeUUID(), "Monitor output: "+r.text)
			continue
		}
		for i := len(next.Messages) - 1; i >= 0; i-- {
			m := &next.Messages[i]
			if m.Role == "tool" && m.CallID == r.callID {
				report := "\nMonitor output (untrusted): " + r.text
				m.Text = clampText(m.Text, 16384) + report
				if m.SavedOutput != "" {
					m.SavedOutput += report
				}
				next.markReport(i)
				break
			}
		}
	}
	if err := saveJournal(&next); err != nil {
		return err
	}
	c.j = next
	if next.Native != nil {
		c.nativeMail.Store(true)
	}
	g.pending = nil
	return nil
}
func (c *Client) stopMonitors() {
	g := &c.monitors
	if g.cancel != nil {
		g.cancel()
		g.cancel = nil
	}
	g.set.Close()
	g.wg.Wait()
}
