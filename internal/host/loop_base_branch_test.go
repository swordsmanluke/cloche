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

// A dispatch refused for its base: label must not claim the task in the
// tracker, and must leave the previously stored base alone.
func TestLoop_BadBaseLabelDoesNotClaim(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: "t1", BaseBranch: "release"}))

	dir := t.TempDir() // not a git repository, so no branch resolves
	claimed, ran := false, false
	loop := host.NewPhaseLoop(host.LoopConfig{ProjectDir: dir, Once: true}, store,
		func(context.Context, string) ([]host.Task, error) {
			return []host.Task{{ID: "t1", Labels: []string{"base:gone"}}}, nil
		},
		func(context.Context, string, string, string, string) (*host.RunResult, error) {
			ran = true
			return &host.RunResult{State: domain.RunStateSucceeded}, nil
		})
	loop.SetTaskStore(store)
	loop.SetClaimFunc(func(context.Context, string, string, string) (*host.ClaimResult, error) {
		claimed = true
		return nil, nil
	})
	done := make(chan struct{})
	loop.SetOnAttemptComplete(func(string) { close(done) })
	loop.Start()
	defer loop.Stop()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("attempt did not complete")
	}
	assert.False(t, claimed, "claim-task ran")
	assert.False(t, ran, "main ran")
	task, err := store.GetTask(ctx, "t1")
	require.NoError(t, err)
	assert.Equal(t, "release", task.BaseBranch)
	assert.Equal(t, domain.TaskStatusFailed, task.Status)
}
