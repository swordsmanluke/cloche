package web

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// failingCaptures is a CaptureStore whose reads always fail.
type failingCaptures struct{}

func (failingCaptures) SaveCapture(context.Context, string, *domain.StepExecution) error {
	return nil
}

func (failingCaptures) GetCaptures(context.Context, string) ([]*domain.StepExecution, error) {
	return nil, errors.New("captures unavailable")
}

func twoAttemptTask() *domain.Task {
	return &domain.Task{
		ID:    "task-1",
		Title: "Fix the thing",
		Attempts: []*domain.Attempt{
			{ID: "att-1", TaskID: "task-1"},
			{ID: "att-2", TaskID: "task-1"},
		},
	}
}

func TestAttemptNumber(t *testing.T) {
	t.Run("second attempt is numbered 2", func(t *testing.T) {
		task := twoAttemptTask()
		first := &domain.Run{ID: "r1", AttemptID: "att-1"}
		second := &domain.Run{ID: "r2", AttemptID: "att-2"}
		assert.Equal(t, 1, attemptNumber(task, first))
		assert.Equal(t, 2, attemptNumber(task, second))
	})

	t.Run("run without a task record is attempt 1", func(t *testing.T) {
		assert.Equal(t, 1, attemptNumber(nil, &domain.Run{ID: "r", AttemptID: "att-2"}))
	})

	t.Run("attempt missing from the task is attempt 1", func(t *testing.T) {
		assert.Equal(t, 1, attemptNumber(twoAttemptTask(), &domain.Run{ID: "r", AttemptID: "att-unknown"}))
	})
}

func TestTaskDisplayTitle(t *testing.T) {
	t.Run("task title wins over the run's own task title", func(t *testing.T) {
		run := &domain.Run{TaskTitle: "Stale title from dispatch"}
		assert.Equal(t, "Fix the thing", taskDisplayTitle(twoAttemptTask(), run))
	})

	t.Run("task with empty title falls back to the run's", func(t *testing.T) {
		task := &domain.Task{ID: "t"}
		assert.Equal(t, "From dispatch", taskDisplayTitle(task, &domain.Run{TaskTitle: "From dispatch"}))
	})

	t.Run("ad-hoc run shows the title stored on the run", func(t *testing.T) {
		assert.Equal(t, "Ad-hoc job", taskDisplayTitle(nil, &domain.Run{TaskTitle: "Ad-hoc job"}))
	})

	t.Run("empty when nothing is stored", func(t *testing.T) {
		assert.Equal(t, "", taskDisplayTitle(nil, &domain.Run{}))
		assert.Equal(t, "", taskDisplayTitle(nil, nil))
	})
}

func TestRunRepositories(t *testing.T) {
	t.Run("multi-repo run lists all repositories in order, ahead of the single field", func(t *testing.T) {
		run := &domain.Run{Repository: "legacy", Repositories: []string{"web", "api", "docs"}}
		assert.Equal(t, []string{"web", "api", "docs"}, runRepositories(run))
	})

	t.Run("legacy run with only the single field is attributed to it", func(t *testing.T) {
		assert.Equal(t, []string{"api"}, runRepositories(&domain.Run{Repository: "api"}))
	})

	t.Run("unattributed run belongs to no repository", func(t *testing.T) {
		assert.Empty(t, runRepositories(&domain.Run{}))
	})
}

func TestRepositoriesForRun(t *testing.T) {
	h, store := setupHandler(t)
	ctx := context.Background()

	multi := domain.NewRun("multi", "develop")
	multi.Repositories = []string{"web", "api"}
	require.NoError(t, store.CreateRun(ctx, multi))
	bare := domain.NewRun("bare", "develop")
	require.NoError(t, store.CreateRun(ctx, bare))

	cache := map[string][]string{}
	assert.Equal(t, []string{"web", "api"}, h.repositoriesForRun(ctx, "multi", cache))
	assert.Equal(t, []string{"web", "api"}, cache["multi"], "result is cached")

	assert.Empty(t, h.repositoriesForRun(ctx, "bare", cache))
	_, cached := cache["bare"]
	assert.True(t, cached, "an unattributed run is cached too")

	assert.Empty(t, h.repositoriesForRun(ctx, "no-such-run", cache))
	_, cached = cache["no-such-run"]
	assert.True(t, cached, "an unknown run is cached so it is not looked up again")

	assert.Empty(t, h.repositoriesForRun(ctx, "", cache))
	_, cached = cache[""]
	assert.False(t, cached, "an empty run ID is not looked up or cached")

	// A cached entry is served without touching the store.
	cache["multi"] = []string{"from-cache"}
	assert.Equal(t, []string{"from-cache"}, h.repositoriesForRun(ctx, "multi", cache))
}

func TestRunStartTime(t *testing.T) {
	own := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	attemptStart := own.Add(-time.Hour)
	task := &domain.Task{Attempts: []*domain.Attempt{{ID: "att-1", StartedAt: attemptStart}}}

	t.Run("run's own start wins over the attempt's", func(t *testing.T) {
		run := &domain.Run{AttemptID: "att-1", StartedAt: own}
		assert.Equal(t, own, runStartTime(run, task))
	})

	t.Run("pending run falls back to its attempt's start", func(t *testing.T) {
		run := &domain.Run{AttemptID: "att-1"}
		assert.Equal(t, attemptStart, runStartTime(run, task))
	})

	t.Run("zero time without a start or a matching attempt", func(t *testing.T) {
		assert.True(t, runStartTime(&domain.Run{AttemptID: "att-1"}, nil).IsZero())
		assert.True(t, runStartTime(&domain.Run{AttemptID: "other"}, task).IsZero())
	})
}

func TestCurrentStepStart(t *testing.T) {
	ctx := context.Background()
	base := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)

	t.Run("latest start of a still-running step", func(t *testing.T) {
		h, store := setupHandler(t)
		require.NoError(t, store.CreateRun(ctx, domain.NewRun("r", "develop")))
		save := func(e *domain.StepExecution) { require.NoError(t, store.SaveCapture(ctx, "r", e)) }
		save(&domain.StepExecution{StepName: "build", StartedAt: base})
		save(&domain.StepExecution{StepName: "build", Result: "success", CompletedAt: base.Add(time.Minute)})
		save(&domain.StepExecution{StepName: "lint", StartedAt: base.Add(2 * time.Minute)})
		save(&domain.StepExecution{StepName: "test", StartedAt: base.Add(5 * time.Minute)})
		assert.True(t, base.Add(5*time.Minute).Equal(h.currentStepStart(ctx, "r")))
	})

	t.Run("a step that completed after restarting is no longer running", func(t *testing.T) {
		h, store := setupHandler(t)
		require.NoError(t, store.CreateRun(ctx, domain.NewRun("r", "develop")))
		save := func(e *domain.StepExecution) { require.NoError(t, store.SaveCapture(ctx, "r", e)) }
		save(&domain.StepExecution{StepName: "test", StartedAt: base})
		save(&domain.StepExecution{StepName: "test", Result: "fail", CompletedAt: base.Add(time.Minute)})
		save(&domain.StepExecution{StepName: "fix", StartedAt: base.Add(2 * time.Minute)})
		save(&domain.StepExecution{StepName: "fix", Result: "success", CompletedAt: base.Add(3 * time.Minute)})
		assert.True(t, h.currentStepStart(ctx, "r").IsZero())
	})

	t.Run("zero when the run has no captures", func(t *testing.T) {
		h, _ := setupHandler(t)
		assert.True(t, h.currentStepStart(ctx, "none").IsZero())
	})

	t.Run("zero when reading captures fails", func(t *testing.T) {
		h, _ := setupHandler(t)
		h.captures = failingCaptures{}
		assert.True(t, h.currentStepStart(ctx, "r").IsZero())
	})
}
