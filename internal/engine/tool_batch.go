package engine

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"deltafx/internal/conversation"
)

type toolJob struct {
	output    toolOutput
	err       error
	run       func(context.Context) (toolOutput, error)
	after     func()
	saveUsage func() error
}

func parallelRead(name string) bool {
	switch name {
	case "read_file", "read_tool_result", "list_files", "glob_files", "grep_files", "web_fetch", "web_search":
		return true
	}
	return false
}

func readGroupLen(calls []conversation.Call) int {
	for i, call := range calls {
		if !parallelRead(call.Name) {
			return i
		}
	}
	return len(calls)
}

func (c *Client) runReadGroup(ctx context.Context, calls []conversation.Call, known map[string]bool, tools []conversation.Tool, queue *SteeringQueue, scopes *scopedBatch, catalog *mcpToolbox) []toolJob {
	jobs := make([]toolJob, len(calls))
	stop := ""
	for i, call := range calls {
		c.emit(toolStarted(call))
		job := &jobs[i]
		if stop != "" {
			job.err = fmt.Errorf("hook stopped the turn: %s", stop)
			continue
		}
		job.output, job.err = c.prepareTool(ctx, call, known, tools, queue, scopes, catalog, job)
		stop = job.output.stop
	}
	runCtx, end := queue.interruptible(ctx)
	runReadJobs(runCtx, jobs)
	end()
	return jobs
}

// Only the I/O runs concurrently. Admission, hook outcomes, accounting and
// the journal all belong to the turn goroutine and preserve proposal order.
func runReadJobs(ctx context.Context, jobs []toolJob) {
	var group sync.WaitGroup
	for i := range jobs {
		job := &jobs[i]
		if job.run == nil {
			continue
		}
		group.Go(func() {
			review := job.output.review
			if err := ctx.Err(); err != nil {
				job.err = err
			} else {
				job.output, job.err = job.run(ctx)
			}
			job.output.review = review
			if errors.Is(job.err, context.Canceled) && errors.Is(context.Cause(ctx), errSteered) {
				job.err = errSteered
			}
		})
	}
	group.Wait()
	for i := range jobs {
		job := &jobs[i]
		if job.saveUsage != nil {
			if err := job.saveUsage(); err != nil {
				job.err = err
			}
		}
		if job.after != nil {
			job.after()
		}
	}
}
