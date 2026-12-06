package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestStartTimings_SavedInOrderPerRunAndDeletedWithTheRun(t *testing.T) {
	ctx := context.Background()
	s, err := NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	require.NoError(t, s.CreateRun(ctx, domain.NewRun("r1", "develop")))

	normal := domain.StartTimings{Phases: []domain.PhaseTiming{{Phase: domain.PhaseCreate, Duration: 1500 * time.Microsecond}}}
	locked := domain.StartTimings{Locked: true, Phases: []domain.PhaseTiming{{Phase: domain.PhaseEgress, Duration: time.Second}, {Phase: domain.PhaseCreate, Duration: time.Second}}}
	require.NoError(t, s.SaveStartTimings(ctx, "r1", normal))
	require.NoError(t, s.SaveStartTimings(ctx, "r1", locked))
	require.NoError(t, s.SaveStartTimings(ctx, "other", normal))

	got, err := s.StartTimings(ctx, "r1")
	require.NoError(t, err)
	assert.Equal(t, []domain.StartTimings{normal, locked}, got)

	none, err := s.StartTimings(ctx, "unknown")
	require.NoError(t, err)
	assert.Empty(t, none)

	require.NoError(t, s.DeleteRun(ctx, "r1"))
	got, err = s.StartTimings(ctx, "r1")
	require.NoError(t, err)
	assert.Empty(t, got)
}
