package ports_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

type fakeSuperseder struct {
	runs    []*domain.Run
	listErr error
	updated []string
}

func (f *fakeSuperseder) ListRunsFiltered(context.Context, domain.RunListFilter) ([]*domain.Run, error) {
	return f.runs, f.listErr
}
func (f *fakeSuperseder) UpdateRun(_ context.Context, r *domain.Run) error {
	f.updated = append(f.updated, r.ID)
	return nil
}

func mkRun(id, attempt string, state domain.RunState, title string) *domain.Run {
	r := domain.NewRun(id, "main")
	r.AttemptID, r.State, r.ParkedTitle = attempt, state, title
	return r
}

func TestSupersedeBudgetParkedRuns(t *testing.T) {
	f := &fakeSuperseder{runs: []*domain.Run{
		mkRun("old", "a1", domain.RunStateParked, domain.ParkedTitleBudget),
		mkRun("same", "a2", domain.RunStateParked, domain.ParkedTitleBudget),
		mkRun("quiesce", "a1", domain.RunStateParked, ""),
		mkRun("failed", "a1", domain.RunStateFailed, domain.ParkedTitleBudget),
	}}
	ports.SupersedeBudgetParkedRuns(context.Background(), f, "t", "a2")
	assert.Equal(t, []string{"old"}, f.updated)
	assert.Equal(t, domain.RunStateCancelled, f.runs[0].State)
	assert.Equal(t, domain.RunStateParked, f.runs[1].State)
	assert.Equal(t, domain.RunStateParked, f.runs[2].State)
	assert.Equal(t, domain.RunStateFailed, f.runs[3].State)
}

func TestSupersedeBudgetParkedRuns_ListErrorAndSentinel(t *testing.T) {
	f := &fakeSuperseder{listErr: errors.New("boom")}
	ports.SupersedeBudgetParkedRuns(context.Background(), f, "t", "a2")
	assert.Empty(t, f.updated)
	f = &fakeSuperseder{runs: []*domain.Run{mkRun("old", "a1", domain.RunStateParked, domain.ParkedTitleBudget)}}
	ports.SupersedeBudgetParkedRuns(context.Background(), f, "", "a2")
	assert.Empty(t, f.updated)
}
