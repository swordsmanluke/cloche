package grpc_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
)

// Startup releases every orphaned task through ReleaseTask in one daemon, so
// a second release (and a release after an earlier failed one) must still be
// recorded and run, not collide with the first release's run record.
func TestServer_ReleaseTask_RepeatedReleasesEachRun(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	released := filepath.Join(dir, "released.log")
	wf := `workflow release-task {
  host {}

  step release {
    run     = "echo $CLOCHE_TASK_ID >> ` + released + `"
    results = [success, fail]
  }

  release:success -> done
  release:fail    -> abort
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "host.cloche"), []byte(wf), 0o644))

	srv := server.NewClocheServerWithCaptures(store, store, nil, "")
	ctx := context.Background()
	require.NoError(t, srv.ReleaseTask(ctx, dir, "alpha-1"))
	require.NoError(t, srv.ReleaseTask(ctx, dir, "beta-7"))

	data, err := os.ReadFile(released)
	require.NoError(t, err)
	assert.Equal(t, "alpha-1\nbeta-7\n", string(data))
}

// Startup: the stale-run sweep fails an orphaned auto run and the real server
// runs the project's release-task phase once for its task.
func TestServer_ReleaseTask_RunsForAnOrphanedAutoRunAtStartup(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	released := filepath.Join(dir, "released.log")
	wf := `workflow release-task {
  host {}

  step release {
    run     = "echo $CLOCHE_TASK_ID >> ` + released + `"
    results = [success, fail]
  }

  release:success -> done
  release:fail    -> abort
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "host.cloche"), []byte(wf), 0o644))
	ctx := context.Background()
	run := domain.NewRun("r-100", "main")
	run.ProjectDir, run.TaskID, run.IsHost = dir, "alpha-1", true
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	failed, err := store.FailStaleRuns(ctx)
	require.NoError(t, err)
	host.ReleaseOrphanedTasks(ctx, failed, server.NewClocheServerWithCaptures(store, store, nil, ""), store, store, time.Now(), io.Discard)

	data, err := os.ReadFile(released)
	require.NoError(t, err)
	assert.Equal(t, "alpha-1\n", string(data))
}

// Startup: a loop run the previous daemon's shutdown cancelled has its task
// released through the project's release-task phase.
func TestServer_ReleaseTask_RunsForAShutdownCancelledRunAtStartup(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	released := filepath.Join(dir, "released.log")
	wf := `workflow release-task {
  host {}

  step release {
    run     = "echo $CLOCHE_TASK_ID >> ` + released + `"
    results = [success, fail]
  }

  release:success -> done
  release:fail    -> abort
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "host.cloche"), []byte(wf), 0o644))
	ctx := context.Background()
	run := domain.NewRun("r-100", "main")
	run.ProjectDir, run.TaskID, run.IsHost = dir, "alpha-1", true
	run.Start()
	run.CancelForShutdown()
	require.NoError(t, store.CreateRun(ctx, run))

	runs, err := store.TakeShutdownCancelledRuns(ctx)
	require.NoError(t, err)
	host.ReleaseOrphanedTasks(ctx, runs, server.NewClocheServerWithCaptures(store, store, nil, ""), store, store, time.Now(), io.Discard)

	data, err := os.ReadFile(released)
	require.NoError(t, err)
	assert.Equal(t, "alpha-1\n", string(data))
}

// A failed release leaves the shutdown marker, so the next startup finds the
// run again; once a release succeeds the marker is cleared.
func TestServer_ReleaseTask_FailedReleaseKeepsShutdownMarkerForNextSweep(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	hostFile := filepath.Join(dir, ".cloche", "host.cloche")
	wf := func(cmd string) string {
		return `workflow release-task {
  host {}

  step release {
    run     = "` + cmd + `"
    results = [success, fail]
  }

  release:success -> done
  release:fail    -> abort
}
`
	}
	ctx := context.Background()
	run := domain.NewRun("r-100", "main")
	run.ProjectDir, run.TaskID, run.IsHost = dir, "alpha-1", true
	run.Start()
	run.CancelForShutdown()
	require.NoError(t, store.CreateRun(ctx, run))
	srv := server.NewClocheServerWithCaptures(store, store, nil, "")

	require.NoError(t, os.WriteFile(hostFile, []byte(wf("exit 1")), 0o644))
	runs, err := store.TakeShutdownCancelledRuns(ctx)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	host.ReleaseOrphanedTasks(ctx, runs, srv, store, store, time.Now(), io.Discard)

	runs, err = store.TakeShutdownCancelledRuns(ctx)
	require.NoError(t, err)
	require.Len(t, runs, 1, "the failed release left the marker")

	require.NoError(t, os.WriteFile(hostFile, []byte(wf("true")), 0o644))
	host.ReleaseOrphanedTasks(ctx, runs, srv, store, store, time.Now(), io.Discard)

	runs, err = store.TakeShutdownCancelledRuns(ctx)
	require.NoError(t, err)
	assert.Empty(t, runs, "a successful release cleared the marker")
}
