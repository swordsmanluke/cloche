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
	// Best effort: the page renders from whatever the store can list; loop
	// occupancy below still contributes projects if listing fails.
	dirs, _ := h.store.ListProjects(ctx)
	// A project whose loop has only queued work may have no runs yet.
	have := map[string]bool{}
	for _, d := range dirs {
		have[d] = true
	}
	if h.occupancyProvider != nil {
		for _, p := range h.occupancyProvider.AllLoopOccupancy() {
			if p.ProjectDir != "" && !have[p.ProjectDir] {
				dirs = append(dirs, p.ProjectDir)
			}
		}
	}
	sort.Strings(dirs)
	slugs := projectSlugs(dirs)
	now := time.Now()
	queuedRepos := map[string][]string{}

	inSlot := map[string]bool{}
	for _, dir := range dirs {
		if h.occupancyProvider == nil {
			break
		}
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
				inSlot[row.RunID] = true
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
				RunID: q.RunID, TaskID: id, TaskTitle: h.queuedTitle(ctx, q), Project: slugs[dir], ProjectSlug: slugs[dir], Waiting: wait,
				Repositories: h.repositoriesForRun(ctx, q.RunID, queuedRepos),
			})
		}
	}
	h.appendRunsOutsideSlots(ctx, &snap, inSlot, slugs, now)
	return snap
}

// appendRunsOutsideSlots adds a row for every top-level run in state running
// that no loop slot holds: runs started by hand, runs that outlive a stopped
// loop, and runs with no project. They use no slot, so they are marked NoSlot.
func (h *Handler) appendRunsOutsideSlots(ctx context.Context, snap *StatusSnapshot, inSlot map[string]bool, slugs map[string]string, now time.Time) {
	// Best effort: a failed listing leaves just the loop slots' rows.
	runs, err := h.store.ListRunsFiltered(ctx, domain.RunListFilter{State: domain.RunStateRunning})
	if err != nil {
		return
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].StartedAt.Before(runs[j].StartedAt) })
	for _, r := range runs {
		// Child runs are the host run's container steps, shown under their parent.
		if r.State != domain.RunStateRunning || inSlot[r.ID] || r.ParentRunID != "" {
			continue
		}
		if row, ok := h.liveRunningRow(ctx, OccupancySlot{RunID: r.ID, TaskID: r.TaskID}, slugs[r.ProjectDir], now); ok {
			row.NoSlot = true
			snap.Running = append(snap.Running, row)
		}
	}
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
	// Elapsed is the whole attempt's age; an attempt can span several runs.
	elapsedFrom := attemptStart(task, run)
	if !elapsedFrom.IsZero() && now.After(elapsedFrom) {
		row.Elapsed = now.Sub(elapsedFrom)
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

// attemptStart is when run's attempt began, or the run's own start when the
// task or attempt is unknown.
func attemptStart(task *domain.Task, run *domain.Run) time.Time {
	if task != nil {
		for _, a := range task.Attempts {
			if a.ID == run.AttemptID && !a.StartedAt.IsZero() {
				return a.StartedAt
			}
		}
	}
	return run.StartedAt
}

func (h *Handler) captureList(ctx context.Context, runID string) []*domain.StepExecution {
	if h.captures == nil {
		return nil
	}
	// Best effort: no captures renders zero tokens.
	caps, _ := h.captures.GetCaptures(ctx, runID)
	return caps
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

// queuedTitle is the title of a queued task: the Task record's, else the
// title of its run (a resuming run). Empty when neither is known.
func (h *Handler) queuedTitle(ctx context.Context, q QueuedItem) string {
	// A failed lookup only means no title: the queued row falls back to the id,
	// so the errors are deliberately ignored.
	var task *domain.Task
	if h.taskStore != nil && q.TaskID != "" {
		task, _ = h.taskStore.GetTask(ctx, q.TaskID)
	}
	var run *domain.Run
	if q.RunID != "" {
		run, _ = h.store.GetRun(ctx, q.RunID)
	}
	if t := taskDisplayTitle(task, run); t != "" {
		return t
	}
	if run != nil {
		return run.Title
	}
	return ""
}
