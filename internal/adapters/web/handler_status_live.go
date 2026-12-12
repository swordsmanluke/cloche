package web

import (
	"context"
	"sort"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// liveStatusRuns builds the Status page's Running table and queued rows from
// the daemon's real state: loop occupancy (slots, queue) for who is running
// and waiting, and the run/capture/task stores for each run's progress.
func (h *Handler) liveStatusRuns(ctx context.Context) StatusSnapshot {
	var snap StatusSnapshot
	if h.occupancyProvider == nil {
		return snap
	}
	// Best effort: the page renders from whatever the store can list; loop
	// occupancy below still contributes projects if listing fails.
	dirs, _ := h.store.ListProjects(ctx)
	// A project whose loop has only queued work may have no runs yet.
	have := map[string]bool{}
	for _, d := range dirs {
		have[d] = true
	}
	for _, p := range h.occupancyProvider.AllLoopOccupancy() {
		if p.ProjectDir != "" && !have[p.ProjectDir] {
			dirs = append(dirs, p.ProjectDir)
		}
	}
	sort.Strings(dirs)
	slugs := projectSlugs(dirs)
	now := time.Now()
	queuedRepos := map[string][]string{}

	for _, dir := range dirs {
		occ, ok := h.occupancyProvider.LoopOccupancySnapshot(dir)
		if !ok {
			continue
		}
		snap.Slots += occ.MaxConcurrency
		if snap.ProjectSlots == nil {
			snap.ProjectSlots = map[string]int{}
		}
		snap.ProjectSlots[slugs[dir]] = occ.MaxConcurrency
		for _, sl := range occ.Slots {
			if row, ok := h.liveRunningRow(ctx, sl, slugs[dir], now); ok {
				snap.Running = append(snap.Running, row)
			}
		}
		for _, q := range occ.Queued {
			since, _ := time.Parse(time.RFC3339, q.Since)
			wait := time.Duration(0)
			if !since.IsZero() && now.After(since) {
				wait = now.Sub(since)
			}
			id := q.TaskID
			if id == "" {
				id = q.RunID
			}
			snap.Queued = append(snap.Queued, StatusQueuedRun{
				RunID: q.RunID, TaskID: id, Project: slugs[dir], ProjectSlug: slugs[dir], Waiting: wait,
				Repositories: h.repositoriesForRun(ctx, q.RunID, queuedRepos),
			})
		}
	}
	return snap
}

func (h *Handler) liveRunningRow(ctx context.Context, sl OccupancySlot, slug string, now time.Time) (StatusRunningRun, bool) {
	run, err := h.store.GetRun(ctx, sl.RunID)
	if err != nil || run == nil {
		return StatusRunningRun{}, false
	}
	var task *domain.Task
	if h.taskStore != nil && run.TaskID != "" {
		// A missing task only costs the title and attempt label (falls back to the run).
		task, _ = h.taskStore.GetTask(ctx, run.TaskID)
	}
	taskID := run.TaskID
	if taskID == "" {
		taskID = run.ID
	}

	row := StatusRunningRun{
		RunID:     run.ID,
		TaskTitle: taskDisplayTitle(task, run),
		TaskID:    taskID,
		Project:   slug,
		Workflow:  run.WorkflowName,
		Attempt:   attemptNumber(task, run),

		Repositories: runRepositories(run),
	}
	if row.TaskTitle == "" {
		row.TaskTitle = run.Title
	}
	if row.TaskTitle == "" {
		row.TaskTitle = taskID
	}

	current := sl.CurrentStep
	if len(run.ActiveSteps) > 0 {
		current = run.ActiveSteps[0]
	}
	row.CurrentStep = current
	if wf := lookupWorkflow(run.ProjectDir, run.WorkflowName); wf != nil {
		row.Steps = stepStates(wf, h.captureList(ctx, run.ID), current)
	}

	since := time.Time{}
	if h.captures != nil {
		since = h.currentStepStart(ctx, run.ID)
	}
	if since.IsZero() {
		since = run.StartedAt
	}
	if !since.IsZero() && now.After(since) {
		row.InStep = now.Sub(since)
	}

	// Agent steps of a host run execute in child container runs.
	ids := []string{run.ID}
	if kids, err := h.store.ListChildRuns(ctx, run.ID); err == nil {
		for _, k := range kids {
			ids = append(ids, k.ID)
		}
	}
	for _, id := range ids {
		row.Tokens += execTokens(h.captureList(ctx, id))
	}
	return row, true
}

func (h *Handler) captureList(ctx context.Context, runID string) []*domain.StepExecution {
	if h.captures == nil {
		return nil
	}
	// Best effort: no captures renders all steps as todo with zero tokens.
	caps, _ := h.captures.GetCaptures(ctx, runID)
	return caps
}

// stepStates returns one state per workflow step, in execution order.
func stepStates(wf *domain.Workflow, execs []*domain.StepExecution, current string) []string {
	var states []string
	for _, name := range orderedStepNames(wf) {
		st := StepTodo
		for _, e := range execs {
			if e.StepName != name || e.Result == "" {
				continue
			}
			if st != StepFailed {
				st = StepDone
			}
			if e.Result == "fail" || e.Result == "error" {
				st = StepFailed
			}
		}
		if name == current {
			st = StepCurrent
		}
		states = append(states, st)
	}
	return states
}

// orderedStepNames lists the workflow's steps breadth-first from the entry
// step along its wires, followed by any unreachable steps by name.
func orderedStepNames(wf *domain.Workflow) []string {
	seen := map[string]bool{}
	var order []string
	queue := []string{wf.EntryStep}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		if _, ok := wf.Steps[n]; !ok || seen[n] {
			continue
		}
		seen[n] = true
		order = append(order, n)
		for _, w := range wf.Wiring {
			if w.From == n {
				queue = append(queue, w.To)
			}
		}
	}
	var rest []string
	for n := range wf.Steps {
		if !seen[n] {
			rest = append(rest, n)
		}
	}
	sort.Strings(rest)
	return append(order, rest...)
}

func execTokens(execs []*domain.StepExecution) int {
	var n int64
	for _, e := range execs {
		if e.Usage != nil {
			n += e.Usage.InputTokens + e.Usage.OutputTokens
		}
	}
	return int(n)
}
