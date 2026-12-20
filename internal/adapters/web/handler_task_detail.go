package web

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// apiAttempt is one attempt's summary for the console's attempt-tab facts row.
type apiAttempt struct {
	AttemptNum  int    `json:"attempt_num"`
	AttemptID   string `json:"attempt_id,omitempty"`
	RunID       string `json:"run_id"`
	Outcome     string `json:"outcome"`
	StartedAt   string `json:"started_at"`
	CompletedAt string `json:"completed_at,omitempty"`
	Duration    string `json:"duration"`
	// RetryReason names the step where the *previous* attempt failed, empty
	// for the first attempt.
	RetryReason string `json:"retry_reason,omitempty"`
	// FailedStep names the step where *this* attempt itself failed, empty if
	// it didn't fail. Used by the needs-you compare view to fetch each
	// attempt's failing-step log (see handleAPIStepOutput).
	FailedStep string `json:"failed_step,omitempty"`
}

// attemptsFromRuns turns a task's runs into its ordered (oldest-first)
// attempts, one per top-level run, and returns those top-level runs in the
// same order.
func (h *Handler) attemptsFromRuns(ctx context.Context, runs []*domain.Run) ([]apiAttempt, []*domain.Run) {
	byID := map[string]*domain.Run{}
	for _, rr := range runs {
		byID[rr.ID] = rr
	}
	parentMap := map[string][]*domain.Run{}
	var topLevel []*domain.Run
	for _, rr := range runs {
		if rr.ParentRunID != "" && byID[rr.ParentRunID] != nil {
			parentMap[rr.ParentRunID] = append(parentMap[rr.ParentRunID], rr)
		} else {
			topLevel = append(topLevel, rr)
		}
	}
	sort.SliceStable(topLevel, func(i, j int) bool {
		return topLevel[i].StartedAt.Before(topLevel[j].StartedAt)
	})

	var attempts []apiAttempt
	var prevFailedStep string
	for i, tr := range topLevel {
		allInAttempt := append([]*domain.Run{tr}, parentMap[tr.ID]...)
		status := taskAggregateStatus(allInAttempt)
		failedStep := h.firstFailedStepLabel(ctx, tr.ID)

		attempts = append(attempts, apiAttempt{
			AttemptNum:  i + 1,
			AttemptID:   tr.AttemptID,
			RunID:       tr.ID,
			Outcome:     status,
			StartedAt:   formatTime(tr.StartedAt),
			CompletedAt: formatTime(tr.CompletedAt),
			Duration:    formatRunTiming(tr.State, tr.StartedAt, tr.CompletedAt),
			RetryReason: prevFailedStep,
			FailedStep:  failedStep,
		})
		prevFailedStep = failedStep
	}

	return attempts, topLevel
}

// firstFailedStepLabel finds the first failed step in runID's flattened step
// tree (host run + inlined child-run steps), returning its name, or "" if
// the run has no failed step.
func (h *Handler) firstFailedStepLabel(ctx context.Context, runID string) string {
	steps, err := h.flattenRun(ctx, runID, 0, -1)
	if err != nil {
		return ""
	}
	for _, s := range steps {
		if s.Result == "fail" || s.Result == "error" {
			return s.StepName
		}
	}
	return ""
}

// handleProjectSubpath serves GET /{name}/{taskID...}: the Task page for
// /{name}/tasks/{task} (CLOCHE-Q322), the repository-filtered Tasks tab for everything else.
// It dispatches here because a /{name}/tasks/{task} pattern is ambiguous with
// /projects/{name}/runs, which the mux refuses to register.
func (h *Handler) handleProjectSubpath(w http.ResponseWriter, r *http.Request) {
	if id, ok := strings.CutPrefix(r.PathValue("taskID"), "tasks/"); ok && id != "" && !strings.Contains(id, "/") {
		h.handleTaskPage(w, r, id)
		return
	}
	if taskID, runID, ok := runPageIDs(r.PathValue("taskID")); ok {
		h.handleRunPage(w, r, taskID, runID)
		return
	}
	if runID, ok := taskLessRunPageID(r.PathValue("taskID")); ok {
		h.handleRunPage(w, r, "", runID)
		return
	}
	if tab := r.PathValue("taskID"); (tab == projectTabWorkflows || tab == projectTabModules) && r.PathValue("name") != SystemProjectSlug {
		h.handleProjectTab(w, r, tab)
		return
	}
	h.handleProjectRepo(w, r)
}

// handleTaskPage serves the Task page, or a 404 page for an unknown project or task.
func (h *Handler) handleTaskPage(w http.ResponseWriter, r *http.Request, taskID string) {
	name := r.PathValue("name")
	dir, slug, ok := h.findProjectDir(r.Context(), name)
	var data taskPageData
	if ok {
		data, ok = h.buildTaskPage(r.Context(), dir, slug, taskID)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		data = taskPageData{Title: "Task not found", Project: name, TaskID: taskID, StatusURL: "/", NotFound: true}
	}
	if err := h.page(r, "task").ExecuteTemplate(w, "layout", data); err != nil {
		fmt.Fprintf(w, "<!-- template error: %v -->", err)
	}
}
