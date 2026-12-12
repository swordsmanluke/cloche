package web

import (
	"context"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// TaskStackRepoCounts is one repository's aggregate counts across every
// group, used to badge the console's repo sub-tabs (see docs/design/
// console-repo-grouping-mock.html, option 1) without a separate request per
// repo. Computed from the project's full, unfiltered stack regardless of any
// ?repo= scoping applied to the rest of the response, and keyed by
// RepositoryConfig.Name ("" holds legacy/unassigned
// runs). The "all repos" badge is the sum of every entry in that map.
type TaskStackRepoCounts struct {
	NeedsYou int `json:"needs_you"`
	Running  int `json:"running"`
	Queued   int `json:"queued"`
	Done     int `json:"done"`
}

// runRepositories returns the full set of repos run is attributed to (see
// domain.ResolveRunRepositories), preferring the persisted Repositories set
// but falling back to the single legacy Repository field for runs recorded
// (or, in tests, constructed) before Repositories existed.
func runRepositories(run *domain.Run) []string {
	if len(run.Repositories) > 0 {
		return run.Repositories
	}
	if run.Repository != "" {
		return []string{run.Repository}
	}
	return nil
}

// repositoriesForRun resolves the set of repos a run belongs to, memoized in
// cache since NeedsYou/Queued entries only carry a RunID and are otherwise
// looked up one at a time.
func (h *Handler) repositoriesForRun(ctx context.Context, runID string, cache map[string][]string) []string {
	if runID == "" {
		return nil
	}
	if repos, ok := cache[runID]; ok {
		return repos
	}
	var repos []string
	if run, err := h.store.GetRun(ctx, runID); err == nil {
		repos = runRepositories(run)
	}
	cache[runID] = repos
	return repos
}

// runStartTime resolves the best available start time for a run: the run's
// own StartedAt once it has actually started, falling back to its attempt's
// StartedAt while still pending (before Run.Start() has set StartedAt).
func runStartTime(run *domain.Run, task *domain.Task) time.Time {
	if !run.StartedAt.IsZero() {
		return run.StartedAt
	}
	if task != nil {
		for _, a := range task.Attempts {
			if a.ID == run.AttemptID {
				return a.StartedAt
			}
		}
	}
	return time.Time{}
}

// currentUnitStart resolves the start time of active's current unit of
// work — the most recent of:
//  1. active's own start (runStartTime),
//  2. the start of its most recently started active child run (a host run
//     re-dispatching a container run for a retry never restarts its own
//     StartedAt, only the child's), and
//  3. the start of the currently executing step (a step_executions row with
//     no completed_at yet, per captures.GetCaptures) on whichever of active
//     or that child is actually executing — covering an in-DSL retry loop
//     (e.g. test:fail -> fix) that loops within a single run without
//     spawning a new one.
//
// Because each of these starts no earlier than the one before it, the latest
// of the three is always well-defined as "the current retry's current step".
func (h *Handler) currentUnitStart(ctx context.Context, active *domain.Run, task *domain.Task) time.Time {
	start := runStartTime(active, task)

	var latestChild *domain.Run
	if children, err := h.store.ListChildRuns(ctx, active.ID); err == nil {
		for _, c := range children {
			if !domain.IsActiveRunState(c.State) {
				continue
			}
			if latestChild == nil || c.StartedAt.After(latestChild.StartedAt) {
				latestChild = c
			}
		}
	}
	if latestChild != nil && latestChild.StartedAt.After(start) {
		start = latestChild.StartedAt
	}

	if h.captures != nil {
		if stepStart := h.currentStepStart(ctx, active.ID); stepStart.After(start) {
			start = stepStart
		}
		if latestChild != nil {
			if stepStart := h.currentStepStart(ctx, latestChild.ID); stepStart.After(start) {
				start = stepStart
			}
		}
	}

	return start
}

// currentStepStart returns the StartedAt of runID's currently executing step
// — a step_executions row whose step_started half (Result == "") has no
// matching step_completed row yet — or the zero time if no step is currently
// executing. Mirrors the pending-row tracking mergeCaptures uses to find
// still-running steps for the step strip.
func (h *Handler) currentStepStart(ctx context.Context, runID string) time.Time {
	caps, err := h.captures.GetCaptures(ctx, runID)
	if err != nil {
		return time.Time{}
	}
	pending := map[string]time.Time{}
	for _, c := range caps {
		if c.Result == "" {
			pending[c.StepName] = c.StartedAt
			continue
		}
		delete(pending, c.StepName)
	}
	var latest time.Time
	for _, t := range pending {
		if t.After(latest) {
			latest = t
		}
	}
	return latest
}

// attemptNumber returns run's 1-based ordinal among task's attempts (ordered
// oldest-first by TaskStore.ListTasks), or 1 when task is nil or the attempt
// can't be found (e.g. an ad-hoc run with no Task record).
func attemptNumber(task *domain.Task, run *domain.Run) int {
	if task != nil {
		for i, a := range task.Attempts {
			if a.ID == run.AttemptID {
				return i + 1
			}
		}
	}
	return 1
}

// taskDisplayTitle prefers the Task record's title, falling back to the
// run's own TaskTitle (persisted from the tracker at dispatch time, so it
// survives the task leaving the loop's in-memory snapshot).
func taskDisplayTitle(task *domain.Task, run *domain.Run) string {
	if task != nil && task.Title != "" {
		return task.Title
	}
	if run != nil {
		return run.TaskTitle
	}
	return ""
}
