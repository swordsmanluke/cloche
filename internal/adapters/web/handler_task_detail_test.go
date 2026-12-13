package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func TestRemovedTaskAPIs_Answer404JSON(t *testing.T) {
	h, store, mgr := setupHandlerWithContainerManager(t)
	dir := t.TempDir()
	slug := filepath.Base(dir)
	seedRunWithContainer(t, store, mgr, "ta-seed", "develop", dir, "cl-kept", true)

	for _, c := range []struct{ method, path string }{
		{"GET", "/api/projects/" + slug + "/tasks/stack"},
		{"GET", "/api/projects/" + slug + "/tasks/some-task/attempts"},
		{"GET", "/api/runs/ta-seed/branch"},
		{"GET", "/api/runs/ta-seed/diff"},
		{"GET", "/api/runs/ta-seed/console"},
		{"GET", "/api/projects/" + slug + "/ledger"},
		{"GET", "/api/projects/" + slug + "/intent/requirements"},
		{"GET", "/api/projects/" + slug + "/intent/domains"},
		{"GET", "/api/projects/" + slug + "/containers"},
		{"DELETE", "/api/projects/" + slug + "/containers"},
		{"DELETE", "/api/containers"},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(c.method, c.path, nil))
		name := c.method + " " + c.path
		assert.Contains(t, []int{http.StatusNotFound, http.StatusMethodNotAllowed}, w.Code, name)
		if json.Valid(w.Body.Bytes()) {
			var fields map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &fields), name)
			assert.Len(t, fields, 1, name)
			assert.Contains(t, fields, "error", name)
		}
		if c.method == "GET" && w.Code == http.StatusNotFound {
			assert.Contains(t, w.Header().Get("Content-Type"), "application/json", name)
		}
	}
	assert.True(t, mgr.containers["cl-kept"], "the retained container is untouched")
	assert.Empty(t, mgr.removed)
}

func TestAttemptsFromRuns_SingleAttempt(t *testing.T) {
	h, store := setupHandler(t)
	ctx := context.Background()

	run := domain.NewRun("main-ta01-develop", "develop")
	run.TaskID = "task-attempts-1"
	run.AttemptID = "ta01"
	run.Start()
	run.Complete(domain.RunStateSucceeded)
	require.NoError(t, store.CreateRun(ctx, run))

	attempts, top := h.attemptsFromRuns(ctx, []*domain.Run{run})
	require.Len(t, attempts, 1)
	require.Len(t, top, 1)
	assert.Equal(t, 1, attempts[0].AttemptNum)
	assert.Equal(t, "ta01", attempts[0].AttemptID)
	assert.Equal(t, "main-ta01-develop", attempts[0].RunID)
	assert.Equal(t, "succeeded", attempts[0].Outcome)
	assert.Empty(t, attempts[0].RetryReason)
}

func TestAttemptsFromRuns_RetryReasonFromPreviousFailure(t *testing.T) {
	h, store := setupHandler(t)
	ctx := context.Background()

	first := domain.NewRun("main-ta02-develop", "develop")
	first.TaskID = "task-attempts-2"
	first.AttemptID = "ta02"
	first.Start()
	require.NoError(t, store.CreateRun(ctx, first))
	require.NoError(t, store.SaveCapture(ctx, first.ID, &domain.StepExecution{
		StepName:    "build",
		Result:      "fail",
		StartedAt:   time.Now().Add(-time.Minute),
		CompletedAt: time.Now(),
	}))
	first.Complete(domain.RunStateFailed)
	require.NoError(t, store.UpdateRun(ctx, first))

	second := domain.NewRun("main-ta03-develop", "develop")
	second.TaskID = "task-attempts-2"
	second.AttemptID = "ta03"
	second.Start()
	second.Complete(domain.RunStateSucceeded)
	require.NoError(t, store.CreateRun(ctx, second))

	attempts, _ := h.attemptsFromRuns(ctx, []*domain.Run{first, second})
	require.Len(t, attempts, 2)
	assert.Empty(t, attempts[0].RetryReason, "first attempt has no prior attempt to retry from")
	assert.Equal(t, "build", attempts[1].RetryReason)
	assert.Equal(t, "build", attempts[0].FailedStep, "first attempt itself failed at build")
	assert.Empty(t, attempts[1].FailedStep, "second attempt succeeded")
}

func TestAPIRunDetail_PollStepFacts(t *testing.T) {
	h, store := setupHandler(t)
	ctx := context.Background()

	run := domain.NewRun("main-pl01-develop", "develop")
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))
	require.NoError(t, store.SaveCapture(ctx, run.ID, &domain.StepExecution{
		StepName:  "wait-for-ci",
		StartedAt: time.Now(),
	}))
	require.NoError(t, store.UpsertPoll(ctx, &ports.PollRecord{
		RunID:      run.ID,
		StepName:   "wait-for-ci",
		StartedAt:  time.Now().Add(-5 * time.Minute),
		LastPollAt: time.Now(),
		PollCount:  3,
	}))

	req := httptest.NewRequest("GET", "/api/runs/main-pl01-develop", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var detail apiRunDetail
	require.NoError(t, json.NewDecoder(w.Body).Decode(&detail))
	require.Len(t, detail.Steps, 1)
	assert.Equal(t, 3, detail.Steps[0].PollCount)
	assert.NotEmpty(t, detail.Steps[0].LastPollAt)
}

func TestAPIRunDetail_TokenUsageAggregation(t *testing.T) {
	h, store := setupHandler(t)
	ctx := context.Background()

	run := domain.NewRun("main-tk01-develop", "develop")
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	now := time.Now()
	require.NoError(t, store.SaveCapture(ctx, run.ID, &domain.StepExecution{
		StepName: "implement", Result: "success", StartedAt: now.Add(-2 * time.Minute), CompletedAt: now,
		Usage: &domain.TokenUsage{InputTokens: 100, OutputTokens: 50, AgentName: "claude"},
	}))
	require.NoError(t, store.SaveCapture(ctx, run.ID, &domain.StepExecution{
		StepName: "review", Result: "success", StartedAt: now.Add(-time.Minute), CompletedAt: now,
		Usage: &domain.TokenUsage{InputTokens: 40, OutputTokens: 10, AgentName: "claude"},
	}))

	req := httptest.NewRequest("GET", "/api/runs/main-tk01-develop", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var detail apiRunDetail
	require.NoError(t, json.NewDecoder(w.Body).Decode(&detail))
	require.Len(t, detail.TokenUsage, 1)
	assert.Equal(t, "claude", detail.TokenUsage[0].AgentName)
	assert.Equal(t, int64(140), detail.TokenUsage[0].InputTokens)
	assert.Equal(t, int64(60), detail.TokenUsage[0].OutputTokens)
}

func TestAPIRunDetail_PromptFileAndGitRevision(t *testing.T) {
	h, store := setupHandler(t)
	ctx := context.Background()
	dir := t.TempDir()

	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	wfText := `workflow develop {
    step implement {
        prompt = file(".cloche/prompts/implement.md")
        results = [success, fail]
    }
    implement:success -> done
    implement:fail -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "develop.cloche"), []byte(wfText), 0o644))

	run := domain.NewRun("main-pf01-develop", "develop")
	run.ProjectDir = dir
	run.BaseSHA = "0123456789abcdef"
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	req := httptest.NewRequest("GET", "/api/runs/main-pf01-develop", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var detail apiRunDetail
	require.NoError(t, json.NewDecoder(w.Body).Decode(&detail))
	assert.Equal(t, ".cloche/prompts/implement.md", detail.PromptFile)
	assert.Equal(t, "0123456", detail.GitRevision)
}
