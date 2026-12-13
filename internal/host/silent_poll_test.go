package host_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
)

// historyTables are the tables a host run writes to: runs, steps (and the
// token usage on them), logs, and the activity feed attention reads.
var historyTables = []string{
	"runs", "step_executions", "log_files", "attempt_logs", "activity_log",
	"step_inputs", "step_polls",
}

func silentPollProject(t *testing.T, listTasksOutput string) (dir string, db *sql.DB, store *sqlite.Store) {
	t.Helper()
	dir = t.TempDir()
	out := filepath.Join(dir, "poll.out")
	require.NoError(t, os.WriteFile(out, []byte(listTasksOutput), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "host.cloche"), []byte(`workflow list-tasks {
  host {}
  step fetch { run = "cat `+out+`" results = [success, fail] }
  fetch:success -> done
  fetch:fail -> abort
}
`), 0o644))
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "cloche.db")+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	require.NoError(t, err)
	store, err = sqlite.NewStoreWithDB(db)
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	return dir, db, store
}

func historyCounts(t *testing.T, db *sql.DB) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, table := range historyTables {
		var n int
		require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM "+table).Scan(&n), table)
		counts[table] = n
	}
	return counts
}

func listTasksFromStore(store *sqlite.Store) func(context.Context, string) ([]host.Task, error) {
	return func(ctx context.Context, projDir string) ([]host.Task, error) {
		tasks, _, err := host.RunListTasksWorkflow(ctx, &host.Runner{Store: store}, projDir)
		return tasks, err
	}
}

// A successful list-tasks poll writes nothing to the run history.
func TestRunListTasksWorkflow_SuccessWritesNoHistory(t *testing.T) {
	dir, db, store := silentPollProject(t, "")
	before := historyCounts(t, db)

	_, err := listTasksFromStore(store)(context.Background(), dir)
	require.NoError(t, err)

	assert.Equal(t, before, historyCounts(t, db))
}

// The loop still dispatches the task a silent poll reports, and the poll adds
// no history.
func TestPhaseLoop_DispatchesFromSilentPoll(t *testing.T) {
	dir, db, store := silentPollProject(t, `{"id":"task-1","status":"open","title":"Ready work"}`+"\n")
	before := historyCounts(t, db)

	var mu sync.Mutex
	var started []string
	loop := host.NewPhaseLoop(host.LoopConfig{ProjectDir: dir, Once: true}, store, listTasksFromStore(store),
		func(_ context.Context, _, taskID, _, _ string) (*host.RunResult, error) {
			mu.Lock()
			started = append(started, taskID)
			mu.Unlock()
			return &host.RunResult{State: domain.RunStateSucceeded}, nil
		})
	done := make(chan struct{})
	loop.SetOnAttemptComplete(func(string) { close(done) })
	loop.Start()
	defer loop.Stop()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		require.FailNow(t, "the loop did not finish an attempt")
	}

	mu.Lock()
	assert.Equal(t, []string{"task-1"}, started)
	mu.Unlock()
	assert.Equal(t, before, historyCounts(t, db))
}
