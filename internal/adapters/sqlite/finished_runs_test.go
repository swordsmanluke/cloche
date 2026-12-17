package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestCountTasksCompletedSince(t *testing.T) {
	ctx := context.Background()
	s, err := NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })

	now := time.Now()
	n := 0
	add := func(dir, task string, state domain.RunState, done time.Time, parent string) {
		n++
		r := domain.NewRun("r"+string(rune('a'+n)), "develop")
		r.ProjectDir, r.TaskID, r.State, r.ParentRunID = dir, task, state, parent
		r.StartedAt, r.CompletedAt = done.Add(-time.Minute), done
		require.NoError(t, s.CreateRun(ctx, r))
	}
	recent := now.Add(-time.Hour)
	add("/a", "t1", domain.RunStateSucceeded, recent, "")
	add("/a", "t1", domain.RunStateSucceeded, recent.Add(time.Minute), "") // same task: counts once
	add("/a", "t2", domain.RunStateSucceeded, recent, "")
	add("/a", "t3", domain.RunStateFailed, recent, "")
	add("/a", "t4", domain.RunStateCancelled, recent, "")
	add("/a", "", domain.RunStateSucceeded, recent, "")
	add("/a", "t5", domain.RunStateSucceeded, recent, "r2") // child run
	add("/a", "t6", domain.RunStateSucceeded, now.Add(-48*time.Hour), "")
	add("/b", "t1", domain.RunStateSucceeded, recent, "")
	add("/c", "t9", domain.RunStateFailed, recent, "")

	got, err := s.CountTasksCompletedSince(ctx, now.Add(-24*time.Hour).UnixMilli())
	require.NoError(t, err)
	require.Equal(t, map[string]int{"/a": 2, "/b": 1}, got)
}
