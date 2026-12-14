package host

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func parkedRun(t *testing.T, store ports.RunStore, id, task, attempt, title string) {
	t.Helper()
	r := domain.NewRun(id, "wf")
	r.TaskID, r.AttemptID = task, attempt
	r.State = domain.RunStateParked
	r.ParkedTitle = title
	require.NoError(t, store.CreateRun(context.Background(), r))
}

func TestSaveAttemptForTask_SupersedesBudgetParkedRuns(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	parkedRun(t, store, "old", "T", "a1", ports.BudgetParkTitle)
	parkedRun(t, store, "quiesce", "T", "a1", "quiesce")
	parkedRun(t, store, "other", "U", "a9", ports.BudgetParkTitle)
	parkedRun(t, store, "same", "T", "a2", ports.BudgetParkTitle)

	l := NewLoop(LoopConfig{}, store, nil)
	id, err := l.saveAttemptForTask(&domain.Attempt{ID: "a2", TaskID: "T"}, "title", "")
	require.NoError(t, err)
	assert.Equal(t, "a2", id)

	want := map[string]domain.RunState{
		"old": domain.RunStateCancelled, "quiesce": domain.RunStateParked,
		"other": domain.RunStateParked, "same": domain.RunStateParked,
	}
	for rid, st := range want {
		r, err := store.GetRun(ctx, rid)
		require.NoError(t, err)
		assert.Equal(t, st, r.State, rid)
	}
}

type listFailsStore struct{ *sqlite.Store }

func (listFailsStore) ListRunsFiltered(context.Context, domain.RunListFilter) ([]*domain.Run, error) {
	return nil, errors.New("boom")
}

func TestSaveAttemptForTask_SupersedeFailureDoesNotFailAttempt(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	l := NewLoop(LoopConfig{}, listFailsStore{store}, nil)
	id, err := l.saveAttemptForTask(&domain.Attempt{ID: "a2", TaskID: "T"}, "title", "")
	require.NoError(t, err)
	assert.Equal(t, "a2", id)
}
