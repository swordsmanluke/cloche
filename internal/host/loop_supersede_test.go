package host_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
)

func parkRun(t *testing.T, store *sqlite.Store, dir, taskID, attemptID, title string) *domain.Run {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: taskID, Title: "t", ProjectDir: dir, CreatedAt: time.Now()}))
	require.NoError(t, store.SaveAttempt(ctx, &domain.Attempt{ID: attemptID, TaskID: taskID, StartedAt: time.Now().Add(-time.Hour), Result: domain.AttemptResultRunning}))
	run := domain.NewRun(domain.GenerateRunID("main", attemptID), "main")
	run.TaskID, run.AttemptID, run.IsHost, run.ProjectDir = taskID, attemptID, true, dir
	run.State = domain.RunStateParked
	run.ParkedTitle = title
	require.NoError(t, store.CreateRun(ctx, run))
	require.NoError(t, store.UpdateRun(ctx, run))
	return run
}

// A loop restart of a task ends the task's budget-parked run; quiesce-parked
// runs and other tasks' budget-parked runs are left alone.
func TestLoop_NewAttemptSupersedesBudgetParkedRun(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	dir := t.TempDir()

	budget := parkRun(t, store, dir, "t1", "aa01", domain.ParkedTitleBudget)
	quiesced := parkRun(t, store, dir, "t1", "aa02", "")
	other := parkRun(t, store, dir, "t2", "bb01", domain.ParkedTitleBudget)

	n, err := store.CountParkedRunsByProject(ctx, dir)
	require.NoError(t, err)
	require.EqualValues(t, 3, n)

	loop := host.NewPhaseLoop(host.LoopConfig{ProjectDir: dir, Once: true}, store,
		func(context.Context, string) ([]host.Task, error) {
			return []host.Task{{ID: "t1"}}, nil
		},
		func(context.Context, string, string, string, string) (*host.RunResult, error) {
			return &host.RunResult{State: domain.RunStateSucceeded}, nil
		})
	loop.SetTaskStore(store)
	done := make(chan struct{})
	loop.SetOnAttemptComplete(func(string) { close(done) })
	loop.Start()
	defer loop.Stop()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("attempt did not complete")
	}

	got, err := store.GetRun(ctx, budget.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateCancelled, got.State)
	got, _ = store.GetRun(ctx, quiesced.ID)
	assert.Equal(t, domain.RunStateParked, got.State, "quiesce-parked run untouched")
	got, _ = store.GetRun(ctx, other.ID)
	assert.Equal(t, domain.RunStateParked, got.State, "other task untouched")
	n, err = store.CountParkedRunsByProject(ctx, dir)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
}
