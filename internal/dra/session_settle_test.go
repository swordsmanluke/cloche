package dra

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
)

type settleRuns struct {
	projects []string
	states   map[string]domain.RunState
}

func (s settleRuns) ListProjects(context.Context) ([]string, error) { return s.projects, nil }

func (s settleRuns) GetRun(_ context.Context, id string) (*domain.Run, error) {
	st, ok := s.states[id]
	if !ok {
		return nil, fmt.Errorf("run %q not found", id)
	}
	return &domain.Run{ID: id, State: st}, nil
}

// Only "running" sessions whose run has ended or is gone are settled; a run
// still active (e.g. parked) and finished sessions are left alone.
func TestSettleInterruptedWakes(t *testing.T) {
	dir := t.TempDir()
	set := func(name, run, result string) {
		require.NoError(t, UpdateSession(dir, name, func(s *Session) {
			s.ID, s.LastRunID, s.LastResult = "sess-"+name, run, result
		}))
	}
	set("failedrun", "r1", "running")
	set("missingrun", "r2", "running")
	set("cancelled", "r3", "running")
	set("parked", "r4", "running")
	set("done", "r5", "succeeded")
	runs := settleRuns{projects: []string{dir}, states: map[string]domain.RunState{
		"r1": domain.RunStateFailed, "r3": domain.RunStateCancelled,
		"r4": domain.RunStateParked, "r5": domain.RunStateSucceeded,
	}}

	n, err := SettleInterruptedWakes(context.Background(), runs)
	require.NoError(t, err)
	assert.Equal(t, 3, n)

	got, err := LoadSessions(dir)
	require.NoError(t, err)
	assert.Equal(t, "failed", got["failedrun"].LastResult)
	assert.Equal(t, "failed", got["missingrun"].LastResult)
	assert.Equal(t, "cancelled", got["cancelled"].LastResult)
	assert.Equal(t, "running", got["parked"].LastResult)
	assert.Equal(t, "succeeded", got["done"].LastResult)
	assert.Equal(t, "sess-failedrun", got["failedrun"].ID, "the session id survives")
}

// A project without a sessions file is not given one.
func TestSettleInterruptedWakes_NoSessionsFile(t *testing.T) {
	dir := t.TempDir()
	n, err := SettleInterruptedWakes(context.Background(), settleRuns{projects: []string{dir}})
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.NoFileExists(t, SessionsPath(dir))
}
