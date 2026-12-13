package sqlite

import (
	"context"
	"database/sql"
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
	a := domain.ProjectSample{ProjectDir: "/a", SlotsBusy: 1, SlotLimit: 2, Queued: 3, PollWaiting: 5, Waits: []time.Duration{0, 90 * time.Second}}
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

// A database from before poll_waiting existed gains the column, reads 0, and
// opening it again is harmless.
func TestHistory_PollWaitingColumnMigrates(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	defer db.Close()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, stmt := range []string{
		`CREATE TABLE history_samples (at INTEGER PRIMARY KEY, disk REAL NOT NULL, cpu REAL NOT NULL, memory REAL NOT NULL, load REAL NOT NULL)`,
		`CREATE TABLE history_projects (at INTEGER NOT NULL, project_dir TEXT NOT NULL, slots_busy INTEGER NOT NULL,
			slot_limit INTEGER NOT NULL, queued INTEGER NOT NULL, waits TEXT NOT NULL DEFAULT '', PRIMARY KEY (at, project_dir)) WITHOUT ROWID`,
		`CREATE TABLE history_meta (id INTEGER PRIMARY KEY CHECK (id = 1), collecting_since INTEGER NOT NULL)`,
	} {
		_, err := db.Exec(stmt)
		require.NoError(t, err)
	}
	_, err = db.Exec(`INSERT INTO history_samples VALUES (?, 1, 2, 3, 4)`, at.UnixMilli())
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO history_projects (at, project_dir, slots_busy, slot_limit, queued) VALUES (?, '/old', 1, 2, 0)`, at.UnixMilli())
	require.NoError(t, err)

	require.NoError(t, migrateHistory(db))
	require.NoError(t, migrateHistory(db), "the column already exists")
	store, err := NewStoreWithDB(db)
	require.NoError(t, err)
	got, err := store.Samples(ctx, at, at.Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, []domain.ProjectSample{{ProjectDir: "/old", SlotsBusy: 1, SlotLimit: 2}}, got[0].Projects)
}
