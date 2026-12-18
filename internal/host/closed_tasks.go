package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/module"
)

// TrackerStatus is a task's status in the task tracker, reduced to what the
// daemon needs: whether the task is still worth running.
type TrackerStatus string

const (
	// TrackerOpen: the task exists and has not been closed.
	TrackerOpen TrackerStatus = "open"
	// TrackerClosed: the tracker reports the task closed (done or cancelled).
	TrackerClosed TrackerStatus = "closed"
	// TrackerUnknown: the tracker has no such task.
	TrackerUnknown TrackerStatus = "unknown"
)

// ErrNoStatusContract is returned by RunTaskStatus when the project defines no
// update-task phase (which carries the read-only action=get lookup). Callers
// treat it as "leave the run alone", so older projects keep working.
var ErrNoStatusContract = errors.New("project defines no update-task contract to look up task status")

// TaskStatusLookup reports a task's status in the project's tracker.
type TaskStatusLookup interface {
	TaskStatus(ctx context.Context, projectDir, taskID string) (TrackerStatus, error)
}

// TrackerPhaseFunc runs a tracker phase; ClocheServer.RunTrackerPhase has this shape.
type TrackerPhaseFunc func(ctx context.Context, projectDir, slot string, inputs map[string]string) (map[string]string, error)

// RunTaskStatus looks taskID up through the update-task phase's read-only
// action=get. A task the tracker does not know is TrackerUnknown, never
// TrackerClosed: closed tasks are reported by the tracker's own status
// (beads "closed", GitHub "closed"), because the list-tasks phase only ever
// returns open tasks and cannot show closure.
func RunTaskStatus(ctx context.Context, run TrackerPhaseFunc, projectDir, taskID string) (TrackerStatus, error) {
	out, err := run(ctx, projectDir, SlotUpdateTask, map[string]string{
		"action":         "get",
		"target_task_id": taskID,
	})
	if err != nil {
		if errors.Is(err, module.ErrSlotNotFound) {
			return TrackerUnknown, ErrNoStatusContract
		}
		return TrackerUnknown, err
	}
	if out["task_found"] != "true" {
		return TrackerUnknown, nil
	}
	if strings.EqualFold(strings.TrimSpace(out["task_status"]), "closed") {
		return TrackerClosed, nil
	}
	return TrackerOpen, nil
}

// ErrTaskClosed is returned when an operation needs an open task but the
// tracker reports it closed.
var ErrTaskClosed = errors.New("task is closed in the tracker")

// RunLister lists runs; the sqlite store satisfies it.
type RunLister interface {
	ListRunsFiltered(ctx context.Context, filter domain.RunListFilter) ([]*domain.Run, error)
}

// TaskRunCanceller cancels the non-terminal runs of a task without touching
// the tracker (the task is already closed there). ClocheServer satisfies it.
type TaskRunCanceller interface {
	CancelTaskRuns(ctx context.Context, projectDir, taskID string) error
}

// taskLookupTimeout bounds each tracker lookup in CancelRunsOfClosedTasks so a
// hung tracker cannot stall daemon startup. A variable so tests can shorten it.
var taskLookupTimeout = 30 * time.Second

// closedTaskSweepTimeout bounds the whole CancelRunsOfClosedTasks sweep. When
// it expires the remaining tasks are skipped with a warning. A variable so
// tests can shorten it.
var closedTaskSweepTimeout = 2 * time.Minute

// lookupTaskStatus runs lookup.TaskStatus bounded by ctx even if the lookup
// ignores it: the call runs in a goroutine and ctx expiry is returned as an
// error. The result channel is buffered so an abandoned goroutine can finish.
func lookupTaskStatus(ctx context.Context, lookup TaskStatusLookup, projectDir, taskID string) (TrackerStatus, error) {
	type result struct {
		status TrackerStatus
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		st, err := lookup.TaskStatus(ctx, projectDir, taskID)
		ch <- result{st, err}
	}()
	select {
	case r := <-ch:
		return r.status, r.err
	case <-ctx.Done():
		return TrackerUnknown, ctx.Err()
	}
}

// CancelRunsOfClosedTasks cancels every pending, waiting or parked run whose
// task the tracker reports closed, so a run left over from before a daemon
// restart does not sit in the list forever. Each (project, task) is looked up
// once. Only an explicit TrackerClosed cancels: a lookup error (including
// ErrNoStatusContract) or TrackerUnknown leaves the run alone and logs a
// warning. Errors never stop the sweep. Each lookup is bounded by
// taskLookupTimeout (even if the lookup ignores its context); a timeout is
// treated like any other lookup error. The whole sweep is bounded by
// closedTaskSweepTimeout: on expiry one warning is logged and the remaining
// tasks are skipped.
func CancelRunsOfClosedTasks(ctx context.Context, runs RunLister, lookup TaskStatusLookup, canceller TaskRunCanceller, logw io.Writer) {
	ctx, stop := context.WithTimeout(ctx, closedTaskSweepTimeout)
	defer stop()
	type key struct{ projectDir, taskID string }
	seen := map[key]bool{}
	for _, state := range []domain.RunState{domain.RunStatePending, domain.RunStateWaiting, domain.RunStateParked} {
		if sweepExpired(ctx, logw) {
			return
		}
		list, err := runs.ListRunsFiltered(ctx, domain.RunListFilter{State: state})
		if err != nil {
			fmt.Fprintf(logw, "warning: startup: listing %s runs: %v\n", state, err)
			continue
		}
		for _, r := range list {
			if r.TaskID == "" {
				continue
			}
			k := key{r.ProjectDir, r.TaskID}
			if seen[k] {
				continue
			}
			seen[k] = true
			if sweepExpired(ctx, logw) {
				return
			}
			lctx, cancel := context.WithTimeout(ctx, taskLookupTimeout)
			status, err := lookupTaskStatus(lctx, lookup, r.ProjectDir, r.TaskID)
			cancel()
			if err != nil {
				fmt.Fprintf(logw, "warning: startup: could not look up task %s (project %s): %v; leaving its runs alone\n", r.TaskID, r.ProjectDir, err)
				continue
			}
			if status != TrackerClosed {
				continue
			}
			fmt.Fprintf(logw, "startup: task %s is closed in the tracker; cancelling its runs (project %s)\n", r.TaskID, r.ProjectDir)
			if err := canceller.CancelTaskRuns(ctx, r.ProjectDir, r.TaskID); err != nil {
				fmt.Fprintf(logw, "warning: startup: cancelling runs of closed task %s: %v\n", r.TaskID, err)
			}
		}
	}
}

// sweepExpired reports whether the sweep's overall deadline has passed, logging
// a warning if so.
func sweepExpired(ctx context.Context, logw io.Writer) bool {
	if ctx.Err() == nil {
		return false
	}
	fmt.Fprintf(logw, "warning: startup: closed-task sweep hit its overall deadline (%v); skipping the remaining tasks\n", closedTaskSweepTimeout)
	return true
}
