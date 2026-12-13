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

func TestRecorder_RecordsWhenCollectionStartedAndEachReading(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	engine := []domain.ProjectSample{{ProjectDir: "/work/app", SlotsBusy: 1, SlotLimit: 2, Queued: 3, PollWaiting: 4, Waits: []time.Duration{2 * time.Minute}}}
	host := domain.HostSample{DiskPercent: 70, CPUPercent: 34, MemoryPercent: 61, Load: 2.4}
	r := Recorder{Store: store,
		Engine: func(context.Context) []domain.ProjectSample { return engine },
		Host:   func() domain.HostSample { return host }}

	started := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	since, err := store.CollectingSince(ctx)
	require.NoError(t, err)
	assert.True(t, since.IsZero(), "nothing is collected before the daemon starts")

	require.NoError(t, r.Start(ctx, started))
	require.NoError(t, r.Start(ctx, started.Add(time.Hour)))
	since, err = store.CollectingSince(ctx)
	require.NoError(t, err)
	assert.True(t, started.Equal(since), "a restart keeps the first start: %v", since)

	for i := 0; i < 3; i++ {
		require.NoError(t, r.Sample(ctx, started.Add(time.Duration(i)*time.Minute)))
	}
	got, err := store.Samples(ctx, started.Add(-time.Minute), started.Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, host, got[2].Host)
	assert.Equal(t, engine, got[2].Projects)
}
