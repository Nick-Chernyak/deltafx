package engine

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"deltafx/internal/conversation"
)

func (c *Client) agentWaitResult(name string, queue *SteeringQueue) (func(context.Context) (toolOutput, error), error) {
	if name != "" && !childName.MatchString(name) {
		return nil, errors.New("invalid worker name")
	}
	wait, err := c.agentWait(name)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (toolOutput, error) {
		waitCtx, end := queue.interruptible(ctx)
		err := wait(waitCtx)
		steered := end()
		if ctx.Err() != nil {
			return toolOutput{}, ctx.Err()
		}
		if err != nil && !steered {
			return toolOutput{}, err
		}
		return textOutput(c.AgentStatus(name))
	}, nil
}

func agentGroupLen(calls []conversation.Call) int {
	seen := make(map[string]bool)
	for i, call := range calls {
		if call.Name != "subagent" {
			return i
		}
		a, err := decodeWorkerRequest(call.Arguments)
		if err != nil || a.Action == "" {
			return max(i, 1)
		}
		if a.Agent != "" {
			if seen[a.Agent] {
				return i
			}
			seen[a.Agent] = true
		}
	}
	return len(calls)
}

// Worker launches return immediately and run their own model loops. Keep
// parent journal writes and hook admission on the owner goroutine; only the
// admitted mailbox waits need separate goroutines to let other launches run.
func (c *Client) runAgentGroup(ctx context.Context, calls []conversation.Call, known map[string]bool, tools []conversation.Tool, queue *SteeringQueue, scopes *scopedBatch, catalog *mcpToolbox) []toolJob {
	jobs := make([]toolJob, len(calls))
	var waits sync.WaitGroup
	var stopReason string
	for i, call := range calls {
		c.emit(toolStarted(call))
		job := &jobs[i]
		if stopReason != "" {
			job.err = fmt.Errorf("hook stopped the turn: %s", stopReason)
			continue
		}
		job.output, job.err = c.prepareTool(ctx, call, known, tools, queue, scopes, catalog, job)
		stopReason = job.output.stop
		if job.run != nil && job.err == nil {
			waits.Add(1)
			go func() {
				defer waits.Done()
				review := job.output.review
				job.output, job.err = job.run(ctx)
				job.output.review = review
			}()
		}
	}
	waits.Wait()
	for i := range jobs {
		if jobs[i].after != nil {
			jobs[i].after()
		}
	}
	return jobs
}
