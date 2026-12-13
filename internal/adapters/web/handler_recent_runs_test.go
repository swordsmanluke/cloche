package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

var recentBase = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

// seedRecentRun stores a finished run that completed `ago` before recentBase.
func seedRecentRun(t *testing.T, store *sqlite.Store, id string, state domain.RunState, ago time.Duration, mods ...func(*domain.Run)) *domain.Run {
	t.Helper()
	run := domain.NewRun(id, "develop")
	run.ProjectDir = "/work/cloche"
	run.State = state
	run.StartedAt = recentBase.Add(-ago - 10*time.Minute)
	run.CompletedAt = recentBase.Add(-ago)
	for _, m := range mods {
		m(run)
	}
	require.NoError(t, store.CreateRun(context.Background(), run))
	return run
}

func getRecent(t *testing.T, h *Handler, query string) (int, recentRunsResponse) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/recent-runs"+query, nil))
	var resp recentRunsResponse
	if w.Code == http.StatusOK {
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	}
	return w.Code, resp
}

func recentIDs(resp recentRunsResponse) []string {
	ids := []string{}
	for _, r := range resp.Runs {
		ids = append(ids, r.RunID)
	}
	return ids
}

func TestAPIRecentRuns_Empty(t *testing.T) {
	h, _ := setupHandler(t)
	code, resp := getRecent(t, h, "?since=2026-12-09T08:14:00Z")
	assert.Equal(t, http.StatusOK, code)
	assert.NotNil(t, resp.Runs)
	assert.Empty(t, resp.Runs)
	assert.Empty(t, resp.Cursor)
	require.NotNil(t, resp.Since)
	assert.Equal(t, recentRunsSince{}, *resp.Since)
}

func TestAPIRecentRuns_NewestFirstSkipsActiveAndChildRuns(t *testing.T) {
	h, store := setupHandler(t)
	seedRecentRun(t, store, "old", domain.RunStateSucceeded, 3*time.Hour)
	seedRecentRun(t, store, "new", domain.RunStateFailed, time.Hour)
	seedRecentRun(t, store, "live", domain.RunStateRunning, 0)
	seedRecentRun(t, store, "child", domain.RunStateSucceeded, time.Minute, func(r *domain.Run) { r.ParentRunID = "old" })

	_, resp := getRecent(t, h, "")
	assert.Equal(t, []string{"new", "old"}, recentIDs(resp))
	assert.Nil(t, resp.Since, "no since param, no counts")
}

func TestAPIRecentRuns_PagingBoundaries(t *testing.T) {
	h, store := setupHandler(t)
	for i := 0; i < 5; i++ {
		seedRecentRun(t, store, string(rune('a'+i)), domain.RunStateSucceeded, time.Duration(i+1)*time.Minute)
	}
	// Two runs finishing at the same instant straddle a page boundary.
	seedRecentRun(t, store, "tie-1", domain.RunStateSucceeded, 10*time.Minute)
	seedRecentRun(t, store, "tie-2", domain.RunStateSucceeded, 10*time.Minute)

	_, p1 := getRecent(t, h, "?limit=3")
	assert.Equal(t, []string{"a", "b", "c"}, recentIDs(p1))
	require.NotEmpty(t, p1.Cursor)
	_, p2 := getRecent(t, h, "?limit=3&before="+p1.Cursor)
	assert.Equal(t, []string{"d", "e", "tie-2"}, recentIDs(p2))
	_, p3 := getRecent(t, h, "?limit=3&before="+p2.Cursor)
	assert.Equal(t, []string{"tie-1"}, recentIDs(p3))
	assert.Empty(t, p3.Cursor, "the last page has no cursor")

	_, exact := getRecent(t, h, "?limit=7")
	assert.Len(t, exact.Runs, 7)
	assert.Empty(t, exact.Cursor, "a page that holds exactly the rest has no cursor")
}

func TestAPIRecentRuns_FailedFilterPages(t *testing.T) {
	h, store := setupHandler(t)
	seedRecentRun(t, store, "f1", domain.RunStateFailed, 1*time.Minute)
	seedRecentRun(t, store, "p1", domain.RunStateSucceeded, 2*time.Minute)
	seedRecentRun(t, store, "f2", domain.RunStateFailed, 3*time.Minute)
	seedRecentRun(t, store, "c1", domain.RunStateCancelled, 4*time.Minute)
	seedRecentRun(t, store, "f3", domain.RunStateFailed, 5*time.Minute)

	_, p1 := getRecent(t, h, "?failed=1&limit=2")
	assert.Equal(t, []string{"f1", "f2"}, recentIDs(p1))
	_, p2 := getRecent(t, h, "?failed=1&limit=2&before="+p1.Cursor)
	assert.Equal(t, []string{"f3"}, recentIDs(p2))
	assert.Empty(t, p2.Cursor)
}

func TestAPIRecentRuns_SinceCountsIgnoreFilterAndPaging(t *testing.T) {
	h, store := setupHandler(t)
	since := recentBase.Add(-4 * time.Hour) // 08:00
	seedRecentRun(t, store, "n1", domain.RunStateFailed, 1*time.Hour)
	seedRecentRun(t, store, "n2", domain.RunStateSucceeded, 2*time.Hour)
	seedRecentRun(t, store, "n3", domain.RunStateFailed, 3*time.Hour)
	seedRecentRun(t, store, "at", domain.RunStateFailed, 4*time.Hour) // exactly at since: not newer
	seedRecentRun(t, store, "o1", domain.RunStateFailed, 5*time.Hour)

	q := "?since=" + since.Format(time.RFC3339)
	_, resp := getRecent(t, h, q+"&limit=1&failed=1")
	assert.Equal(t, []string{"n1"}, recentIDs(resp))
	require.NotNil(t, resp.Since)
	assert.Equal(t, recentRunsSince{Finished: 3, Failed: 2}, *resp.Since)
}

func TestAPIRecentRuns_BadParams(t *testing.T) {
	h, _ := setupHandler(t)
	for _, q := range []string{"?before=garbage", "?since=yesterday"} {
		code, _ := getRecent(t, h, q)
		assert.Equal(t, http.StatusBadRequest, code, q)
	}
}

func TestAPIRecentRuns_RowFields(t *testing.T) {
	h, store := setupHandler(t)
	h.taskStore = store
	ctx := context.Background()
	task := &domain.Task{ID: "task-1", Title: "Fix the bug", Source: domain.TaskSourceExternal, ProjectDir: "/work/cloche", CreatedAt: recentBase.Add(-5 * time.Hour)}
	require.NoError(t, store.SaveTask(ctx, task))
	for _, a := range []*domain.Attempt{
		{ID: "att1", TaskID: "task-1", StartedAt: recentBase.Add(-4 * time.Hour), Result: domain.AttemptResultFailed},
		{ID: "att2", TaskID: "task-1", StartedAt: recentBase.Add(-2 * time.Hour), Result: domain.AttemptResultSucceeded},
	} {
		require.NoError(t, store.SaveAttempt(ctx, a))
	}

	failed := seedRecentRun(t, store, "r1", domain.RunStateFailed, 3*time.Hour, func(r *domain.Run) { r.TaskID, r.AttemptID = "task-1", "att1" })
	require.NoError(t, store.SaveCapture(ctx, "r1", &domain.StepExecution{StepName: "implement", Result: "success",
		StartedAt: failed.StartedAt, CompletedAt: failed.StartedAt.Add(time.Minute), Usage: &domain.TokenUsage{InputTokens: 1000, OutputTokens: 500}}))
	require.NoError(t, store.SaveCapture(ctx, "r1", &domain.StepExecution{StepName: "test", Result: "fail",
		StartedAt: failed.StartedAt, CompletedAt: failed.StartedAt.Add(2 * time.Minute)}))

	seedRecentRun(t, store, "r2", domain.RunStateSucceeded, time.Hour, func(r *domain.Run) { r.TaskID, r.AttemptID = "task-1", "att2" })

	_, resp := getRecent(t, h, "")
	require.Len(t, resp.Runs, 2)
	p, f := resp.Runs[0], resp.Runs[1]
	assert.Equal(t, recentRun{ID: "task-1", RunID: "r2", Title: "Fix the bug", Project: "cloche", ProjectSlug: "cloche", Workflow: "develop",
		Outcome: "passed", Note: "on the retry", Attempts: 2, DurationS: 600, FinishedAt: "2026-12-09T11:00:00Z",
		LogsURL: "/cloche/tasks/task-1/runs/r2?tab=logs"}, p)
	assert.Equal(t, "failed", f.Outcome)
	assert.Equal(t, "/cloche/tasks/task-1/runs/r2?tab=logs", f.LogsURL, "an earlier attempt's row links to the latest attempt")
	assert.Equal(t, "at develop > test", f.Note)
	assert.Equal(t, int64(1500), f.Tokens)
	assert.Equal(t, 1, f.Attempts)
}

func TestAPIRecentRuns_FailedNoteWhileRetrying(t *testing.T) {
	h, store := setupHandler(t)
	h.taskStore = store
	ctx := context.Background()
	require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: "t", Title: "T", Source: domain.TaskSourceExternal, ProjectDir: "/work/cloche", CreatedAt: recentBase.Add(-3 * time.Hour)}))
	require.NoError(t, store.SaveAttempt(ctx, &domain.Attempt{ID: "a1", TaskID: "t", StartedAt: recentBase.Add(-2 * time.Hour), Result: domain.AttemptResultFailed}))
	require.NoError(t, store.SaveAttempt(ctx, &domain.Attempt{ID: "a2", TaskID: "t", StartedAt: recentBase.Add(-30 * time.Minute), Result: domain.AttemptResultRunning}))
	seedRecentRun(t, store, "r1", domain.RunStateFailed, time.Hour, func(r *domain.Run) { r.TaskID, r.AttemptID = "t", "a1" })

	_, resp := getRecent(t, h, "")
	require.Len(t, resp.Runs, 1)
	assert.Equal(t, "attempt 1 · retrying now", resp.Runs[0].Note)
}

func TestAPIRecentRuns_ProjectFilterScopesRunsAndCounts(t *testing.T) {
	h, store := setupHandler(t)
	seedRecentRun(t, store, "mine", domain.RunStateFailed, time.Hour)
	seedRecentRun(t, store, "other", domain.RunStateFailed, 2*time.Hour, func(r *domain.Run) { r.ProjectDir = "/work/other" })

	since := recentBase.Add(-24 * time.Hour).Format(time.RFC3339)
	code, resp := getRecent(t, h, "?project=cloche&since="+since)
	require.Equal(t, http.StatusOK, code)
	require.Len(t, resp.Runs, 1)
	assert.Equal(t, "mine", resp.Runs[0].RunID)
	assert.Equal(t, &recentRunsSince{Finished: 1, Failed: 1}, resp.Since)

	code, _ = getRecent(t, h, "?project=nope")
	assert.Equal(t, http.StatusNotFound, code)
}
