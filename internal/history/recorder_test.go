package history

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestRecorder_KeepsRetentionPeriod(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	r := Recorder{Store: store,
		Engine: func(context.Context) []domain.ProjectSample { return nil },
		Host:   func() domain.HostSample { return domain.HostSample{} }}

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for _, age := range []time.Duration{Retention + time.Minute, Retention - time.Minute} {
		require.NoError(t, r.Sample(ctx, now.Add(-age)))
	}
	require.NoError(t, r.Sample(ctx, now))

	got, err := store.Samples(ctx, now.AddDate(-1, 0, 0), now.Add(time.Minute))
	require.NoError(t, err)
	assert.Len(t, got, 2)
}
