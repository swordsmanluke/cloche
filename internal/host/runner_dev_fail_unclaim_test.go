package host

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// A host run whose dev step failed and whose unclaim step then succeeded must
// end in a terminal state whatever active state the stored row had meanwhile.
func TestRunner_DevFailUnclaimSuccessRecordsTerminalState(t *testing.T) {
	for _, stored := range []domain.RunState{
		domain.RunStateRunning, domain.RunStateParked, domain.RunStateWaiting, domain.RunStatePending,
	} {
		t.Run(string(stored), func(t *testing.T) {
			wf := &domain.Workflow{
				Name:      "main",
				Location:  domain.LocationHost,
				EntryStep: "dev",
				Steps: map[string]*domain.Step{
					"dev":     {Name: "dev", Type: domain.StepTypeScript, Results: []string{"success", "fail"}},
					"unclaim": {Name: "unclaim", Type: domain.StepTypeScript, Results: []string{"success", "fail"}},
				},
				Wiring: []domain.Wire{
					{From: "dev", Result: "success", To: domain.StepDone},
					{From: "dev", Result: "fail", To: "unclaim"},
					{From: "unclaim", Result: "success", To: domain.StepAbort},
					{From: "unclaim", Result: "fail", To: domain.StepAbort},
				},
			}
			store := &fakeStore{runs: map[string]*domain.Run{}}
			exec := engine.StepExecutorFunc(func(ctx context.Context, step *domain.Step) (domain.StepResult, error) {
				if step.Name == "dev" {
					// Something moves the stored row off "running" while dev works.
					r, _ := store.GetRun(ctx, "run-1")
					r.State = stored
					_ = store.UpdateRun(ctx, r)
					return domain.StepResult{Result: "fail"}, nil
				}
				return domain.StepResult{Result: "success"}, nil
			})
			runner := &Runner{Store: store, Executor: exec}

			_, err := runner.RunWorkflowDef(context.Background(), t.TempDir(), wf, "run-1")
			require.NoError(t, err)

			got, err := store.GetRun(context.Background(), "run-1")
			require.NoError(t, err)
			assert.Equal(t, domain.RunStateFailed, got.State)
			assert.NotEmpty(t, got.ErrorMessage)
			assert.False(t, got.CompletedAt.IsZero())
		})
	}
}

// A budget park is deliberate: the killed dev step reports fail and the
// workflow unclaims and aborts, but the resumable park must survive.
func TestRunner_DevFailUnclaimSuccessKeepsBudgetPark(t *testing.T) {
	wf := &domain.Workflow{
		Name:      "main",
		Location:  domain.LocationHost,
		EntryStep: "dev",
		Steps: map[string]*domain.Step{
			"dev":     {Name: "dev", Type: domain.StepTypeScript, Results: []string{"success", "fail"}},
			"unclaim": {Name: "unclaim", Type: domain.StepTypeScript, Results: []string{"success", "fail"}},
		},
		Wiring: []domain.Wire{
			{From: "dev", Result: "success", To: domain.StepDone},
			{From: "dev", Result: "fail", To: "unclaim"},
			{From: "unclaim", Result: "success", To: domain.StepAbort},
			{From: "unclaim", Result: "fail", To: domain.StepAbort},
		},
	}
	store := &fakeStore{runs: map[string]*domain.Run{}}
	exec := engine.StepExecutorFunc(func(ctx context.Context, step *domain.Step) (domain.StepResult, error) {
		if step.Name == "dev" {
			r, _ := store.GetRun(ctx, "run-1")
			r.State = domain.RunStateParked
			r.ParkedTitle = ports.BudgetParkTitle
			_ = store.UpdateRun(ctx, r)
			return domain.StepResult{Result: "fail"}, nil
		}
		return domain.StepResult{Result: "success"}, nil
	})
	runner := &Runner{Store: store, Executor: exec}

	_, err := runner.RunWorkflowDef(context.Background(), t.TempDir(), wf, "run-1")
	require.NoError(t, err)

	got, err := store.GetRun(context.Background(), "run-1")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateParked, got.State)
	assert.Equal(t, ports.BudgetParkTitle, got.ParkedTitle)
	assert.True(t, got.CompletedAt.IsZero())
}
