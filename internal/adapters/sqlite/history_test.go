package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestHistory(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	since, err := store.CollectingSince(ctx)
	require.NoError(t, err)
	assert.True(t, since.IsZero())
	start := time.UnixMilli(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC).UnixMilli())
	require.NoError(t, store.StartCollecting(ctx, start))
	require.NoError(t, store.StartCollecting(ctx, start.Add(time.Hour))) // a restart
	since, err = store.CollectingSince(ctx)
	require.NoError(t, err)
	assert.True(t, since.Equal(start))

	sample := func(minute int, projects ...domain.ProjectSample) domain.HistorySample {
		return domain.HistorySample{At: start.Add(time.Duration(minute) * time.Minute), Projects: projects,
			Host: domain.HostSample{DiskPercent: 1, CPUPercent: 2, MemoryPercent: 3, Load: 4.5}}
	}
	a := domain.ProjectSample{ProjectDir: "/a", SlotsBusy: 1, SlotLimit: 2, Queued: 3, Waits: []time.Duration{0, 90 * time.Second}}
	b := domain.ProjectSample{ProjectDir: "/b", SlotLimit: 1}
	all := []domain.HistorySample{sample(0, a), sample(1), sample(2, a, b), sample(3, b)}
	for _, s := range all {
		require.NoError(t, store.SaveSample(ctx, s))
	}

	got, err := store.Samples(ctx, all[0].At, all[3].At) // [from, to)
	require.NoError(t, err)
	assert.Equal(t, all[:3], got)

	require.NoError(t, store.DeleteSamplesBefore(ctx, all[2].At))
	got, err = store.Samples(ctx, start, start.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, all[2:], got)

	_, err = store.PurgeProject(ctx, "/a")
	require.NoError(t, err)
	got, err = store.Samples(ctx, start, start.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, []domain.ProjectSample{b}, got[0].Projects)
}
