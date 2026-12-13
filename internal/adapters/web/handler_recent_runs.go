package web

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

const (
	recentRunsDefaultLimit = 25
	recentRunsMaxLimit     = 100
)

// recentRun is one finished run in the Status page's Recent panel. The JSON
// shape is what static/status-recent.js renders.
type recentRun struct {
	ID          string `json:"id"` // task ID, or the run ID for a run with no task
	RunID       string `json:"runId"`
	Title       string `json:"title"`
	Project     string `json:"project"`
	ProjectSlug string `json:"projectSlug,omitempty"` // names the project page
	Workflow    string `json:"workflow"`
	Outcome     string `json:"outcome"` // passed | failed | cancelled
	Note        string `json:"note"`
	Attempts    int    `json:"attempts"`
	DurationS   int    `json:"durationSec"`
	Tokens      int64  `json:"tokens"`
	FinishedAt  string `json:"finishedAt"`
	// LogsURL is the Logs tab of the task's latest attempt; empty for a run with no task.
	LogsURL string `json:"logsUrl,omitempty"`
}

// recentRunsSince holds the header counts for ?since=.
type recentRunsSince struct {
	Finished int `json:"finished"`
	Failed   int `json:"failed"`
}

// recentRunsResponse is the payload for GET /api/recent-runs.
type recentRunsResponse struct {
	Runs []recentRun `json:"runs"`
	// Cursor, when set, is the ?before= value that loads the next older page.
	Cursor string `json:"cursor,omitempty"`
	// Since is present only when ?since= was given.
	Since *recentRunsSince `json:"since,omitempty"`
}

func recentCursor(r *domain.Run) string {
	return strconv.FormatInt(r.CompletedAt.UnixMilli(), 10) + "_" + r.ID
}

func parseRecentCursor(s string) (ms int64, id string, ok bool) {
	msStr, id, found := strings.Cut(s, "_")
	ms, err := strconv.ParseInt(msStr, 10, 64)
	return ms, id, found && err == nil && ms > 0
}

// handleAPIRecentRuns serves GET /api/recent-runs: finished runs across all
// projects, newest first. Query: failed=1 (failed runs only), before=<cursor>
// and limit=<n> (paging back), project=<slug> (one project's runs only),
// repo=<name> (with project: only runs attributed to that repository), since=<RFC3339 last visit> (adds the counts of
// runs finished, and failed, after that time — over all runs, not just the
// page or the failed filter).
func (h *Handler) handleAPIRecentRuns(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	w.Header().Set("Content-Type", "application/json")
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}

	fs, ok := h.store.(ports.FinishedRunStore)
	if !ok {
		fail(http.StatusNotImplemented, "recent runs are not supported by this store")
		return
	}

	limit := recentRunsDefaultLimit
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 {
		limit = min(n, recentRunsMaxLimit)
	}
	fq := ports.FinishedRunQuery{FailedOnly: q.Get("failed") == "1", Limit: limit + 1}
	if raw := q.Get("before"); raw != "" {
		ms, id, ok := parseRecentCursor(raw)
		if !ok {
			fail(http.StatusBadRequest, "invalid before cursor")
			return
		}
		fq.BeforeMs, fq.BeforeID = ms, id
	}
	if slug := q.Get("project"); slug != "" {
		dir, _, ok := h.findProjectDir(r.Context(), slug)
		if !ok || dir == "" {
			fail(http.StatusNotFound, "project not found")
			return
		}
		fq.ProjectDir = dir
	}
	var sinceMs int64
	if raw := q.Get("since"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			fail(http.StatusBadRequest, "since must be an RFC3339 time")
			return
		}
		sinceMs = t.UnixMilli()
	}

	ctx := r.Context()
	repo := q.Get("repo")
	runs, err := listFinishedRuns(ctx, fs, fq, repo)
	if err != nil {
		fail(http.StatusInternalServerError, fmt.Sprintf("failed to list finished runs: %v", err))
		return
	}
	resp := recentRunsResponse{Runs: []recentRun{}}
	if len(runs) > limit {
		runs = runs[:limit]
		resp.Cursor = recentCursor(runs[limit-1])
	}
	if sinceMs != 0 {
		finished, failed, err := fs.CountFinishedSince(ctx, sinceMs, fq.ProjectDir)
		if err != nil {
			fail(http.StatusInternalServerError, fmt.Sprintf("failed to count finished runs: %v", err))
			return
		}
		resp.Since = &recentRunsSince{Finished: finished, Failed: failed}
	}

	tasks := map[string]*domain.Task{}
	if h.taskStore != nil {
		var ids []string
		for _, run := range runs {
			if run.TaskID != "" {
				ids = append(ids, run.TaskID)
			}
		}
		if len(ids) > 0 {
			if ts, err := h.taskStore.ListTasksByIDs(ctx, ids); err == nil {
				for _, t := range ts {
					tasks[t.ID] = t
				}
			}
		}
	}
	_, slugs, err := h.systemProjectDirs(ctx)
	if err != nil {
		log.Printf("web: recent runs: %v", err) // rows lose their project links
	}
	logs := h.newLogsLinker(ctx)
	for _, run := range runs {
		var steps []*domain.StepExecution
		if h.captures != nil {
			steps, _ = h.captures.GetCaptures(ctx, run.ID)
		}
		row := buildRecentRun(run, tasks[run.TaskID], steps)
		row.ProjectSlug = slugs[run.ProjectDir]
		row.LogsURL = logs.href(row.ProjectSlug, run.TaskID)
		resp.Runs = append(resp.Runs, row)
	}
	json.NewEncoder(w).Encode(resp)
}

func buildRecentRun(run *domain.Run, task *domain.Task, steps []*domain.StepExecution) recentRun {
	out := recentRun{
		ID: run.TaskID, RunID: run.ID, Title: run.TaskTitle,
		Project: projectLabels([]string{run.ProjectDir})[run.ProjectDir], Workflow: run.WorkflowName,
		Attempts: 1, FinishedAt: run.CompletedAt.UTC().Format(time.RFC3339),
	}
	if out.ID == "" {
		out.ID = run.ID
	}
	if task != nil && task.Title != "" {
		out.Title = task.Title
	}
	if out.Title == "" {
		out.Title = run.Title
	}
	if out.Title == "" {
		out.Title = out.ID
	}
	if d := run.CompletedAt.Sub(run.StartedAt); d > 0 {
		out.DurationS = int(d.Seconds())
	}
	var failing string
	for _, s := range steps {
		if s.Usage != nil {
			out.Tokens += s.Usage.InputTokens + s.Usage.OutputTokens
		}
		if !s.Skipped && s.Result != "" && s.Result != "success" {
			failing = s.StepName
		}
	}

	retrying := false
	if task != nil && run.AttemptID != "" {
		for i, a := range task.Attempts {
			if a.ID == run.AttemptID {
				out.Attempts = i + 1
				retrying = i+1 < len(task.Attempts) && task.Attempts[len(task.Attempts)-1].Result == domain.AttemptResultRunning
			}
		}
	}

	switch run.State {
	case domain.RunStateSucceeded:
		out.Outcome = "passed"
		if out.Attempts > 1 {
			out.Note = "on the retry"
		}
	case domain.RunStateCancelled:
		out.Outcome = "cancelled"
		out.Note = "cancelled"
	default:
		out.Outcome = "failed"
		switch {
		case retrying:
			out.Note = fmt.Sprintf("attempt %d · retrying now", out.Attempts)
		case failing != "":
			out.Note = "at " + run.WorkflowName + " > " + failing
		}
	}
	return out
}

// listFinishedRuns is fs.ListFinishedRuns, narrowed to the runs attributed to
// repo when it is set. The store cannot filter by repository, so it pages
// until fq.Limit runs match or the history ends.
func listFinishedRuns(ctx context.Context, fs ports.FinishedRunStore, fq ports.FinishedRunQuery, repo string) ([]*domain.Run, error) {
	if repo == "" {
		return fs.ListFinishedRuns(ctx, fq)
	}
	var out []*domain.Run
	for cur := fq; ; {
		batch, err := fs.ListFinishedRuns(ctx, cur)
		if err != nil {
			return nil, err
		}
		for _, run := range batch {
			if len(out) < fq.Limit && slices.Contains(runRepositories(run), repo) {
				out = append(out, run)
			}
		}
		if len(out) >= fq.Limit || len(batch) < cur.Limit {
			return out, nil
		}
		last := batch[len(batch)-1]
		cur.BeforeMs, cur.BeforeID = last.CompletedAt.UnixMilli(), last.ID
	}
}
