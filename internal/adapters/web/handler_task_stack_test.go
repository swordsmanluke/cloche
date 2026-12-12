package web

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// Ported from the removed task-stack API tests: these cover the shared
// elapsed-time logic still used by the live status panel.

func TestCurrentUnitStart_FollowsRetriedChildRun(t *testing.T) {
	h, store := setupHandler(t)
	h.taskStore = store
	ctx := context.Background()
	now := time.Now()

	host := domain.NewRun("host-run-1", "main")
	host.TaskID = "task-retry"
	host.IsHost = true
	host.State = domain.RunStateRunning
	host.StartedAt = now.Add(-40 * time.Minute)
	host.ActiveSteps = []string{"develop"}
	require.NoError(t, store.CreateRun(ctx, host))

	child := domain.NewRun("child-run-1", "develop")
	child.TaskID = "task-retry"
	child.ParentRunID = host.ID
	child.ParentStepName = "develop"
	child.State = domain.RunStateRunning
	child.StartedAt = now.Add(-7 * time.Minute)
	require.NoError(t, store.CreateRun(ctx, child))

	start := h.currentUnitStart(ctx, host, nil)
	assert.InDelta(t, 420, now.Sub(start).Seconds(), 5, "must follow the retried child run's own start, not the host's")
}

func TestCurrentUnitStart_FollowsInRunStepRetry(t *testing.T) {
	h, store := setupHandler(t)
	ctx := context.Background()
	now := time.Now()

	run := domain.NewRun("run-steploop", "develop")
	run.TaskID = "task-steploop"
	run.State = domain.RunStateRunning
	run.StartedAt = now.Add(-30 * time.Minute)
	run.ActiveSteps = []string{"fix"}
	require.NoError(t, store.CreateRun(ctx, run))
	require.NoError(t, store.SaveCapture(ctx, run.ID, &domain.StepExecution{StepName: "test", StartedAt: run.StartedAt}))
	require.NoError(t, store.SaveCapture(ctx, run.ID, &domain.StepExecution{StepName: "test", Result: "fail", CompletedAt: now.Add(-20 * time.Minute)}))
	require.NoError(t, store.SaveCapture(ctx, run.ID, &domain.StepExecution{StepName: "fix", StartedAt: now.Add(-6 * time.Minute)}))

	start := h.currentUnitStart(ctx, run, nil)
	assert.InDelta(t, 360, now.Sub(start).Seconds(), 5, "must follow the running step's own start")
}
