package sqlite_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestPurgeListTasksRuns(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	require.NoError(t, err)
	store, err := sqlite.NewStoreWithDB(db)
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	seed := func(id, wf string, state domain.RunState) {
		run := domain.NewRun(id, wf)
		run.State = state
		require.NoError(t, store.CreateRun(ctx, run))
		require.NoError(t, store.SaveCapture(ctx, id, &domain.StepExecution{StepName: "s", Result: "success", StartedAt: time.Now(), CompletedAt: time.Now()}))
		_, err := db.Exec(`INSERT INTO step_inputs (run_id, step_name, attempt, kind, content, created_at) VALUES (?, 's', 1, 'script', ?, 'x')`, id, string(make([]byte, 4000)))
		require.NoError(t, err)
	}
	for i := 0; i < 45; i++ {
		seed(fmt.Sprintf("lt-%d", i), "list-tasks", domain.RunStateSucceeded)
	}
	seed("lt-failed", "list-tasks", domain.RunStateFailed)
	seed("dev-1", "develop", domain.RunStateSucceeded)

	count := func(q string) int {
		var n int
		require.NoError(t, db.QueryRow(q).Scan(&n))
		return n
	}
	_, err = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	require.NoError(t, err)
	before, _ := os.Stat(path)

	res, err := store.PurgeListTasksRuns(ctx, 10) // 5 batches
	require.NoError(t, err)
	assert.EqualValues(t, 45, res.Deleted["runs"])
	assert.EqualValues(t, 45, res.Deleted["step_executions"])
	assert.EqualValues(t, 45, res.Deleted["step_inputs"])
	assert.True(t, res.Vacuumed)

	assert.Equal(t, 2, count(`SELECT COUNT(*) FROM runs`), "failed list-tasks run and other workflow are kept")
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM runs WHERE id = 'lt-failed'`))
	assert.Equal(t, 2, count(`SELECT COUNT(*) FROM step_executions`))
	assert.Equal(t, 0, count(`SELECT COUNT(*) FROM step_inputs WHERE run_id NOT IN (SELECT id FROM runs)`))

	_, err = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	require.NoError(t, err)
	after, _ := os.Stat(path)
	assert.Less(t, after.Size(), before.Size())

	again, err := store.PurgeListTasksRuns(ctx, 10)
	require.NoError(t, err)
	assert.True(t, again.Skipped)
	assert.Zero(t, again.Total())
}
