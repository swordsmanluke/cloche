package sqlite_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
	_ "modernc.org/sqlite"
)

func TestRunStore_CreateAndGet(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	run := domain.NewRun("run-1", "test-workflow")
	run.Start()

	err = store.CreateRun(ctx, run)
	require.NoError(t, err)

	got, err := store.GetRun(ctx, "run-1")
	require.NoError(t, err)
	assert.Equal(t, "run-1", got.ID)
	assert.Equal(t, "test-workflow", got.WorkflowName)
	assert.Equal(t, domain.RunStateRunning, got.State)
}

func TestRunStore_Update(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	run := domain.NewRun("run-1", "test-workflow")
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	run.Complete(domain.RunStateSucceeded)
	require.NoError(t, store.UpdateRun(ctx, run))

	got, err := store.GetRun(ctx, "run-1")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, got.State)
}

func TestRunStore_List(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	run1 := domain.NewRun("run-1", "wf-a")
	run2 := domain.NewRun("run-2", "wf-b")
	require.NoError(t, store.CreateRun(ctx, run1))
	require.NoError(t, store.CreateRun(ctx, run2))

	runs, err := store.ListRuns(ctx, time.Time{})
	require.NoError(t, err)
	assert.Len(t, runs, 2)
}

func TestRunStore_GetNotFound(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	_, err = store.GetRun(context.Background(), "nonexistent")
	assert.Error(t, err)
}

func TestStore_DeleteRun(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Create a run and save a capture for it
	run := domain.NewRun("del-1", "test-workflow")
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))
	require.NoError(t, store.SaveCapture(ctx, "del-1", &domain.StepExecution{
		StepName:  "step1",
		StartedAt: time.Now(),
	}))

	// Delete the run
	err = store.DeleteRun(ctx, "del-1")
	require.NoError(t, err)

	// Verify run is gone
	_, err = store.GetRun(ctx, "del-1")
	assert.Error(t, err)

	// Verify captures are gone
	caps, err := store.GetCaptures(ctx, "del-1")
	require.NoError(t, err)
	assert.Empty(t, caps)
}

func TestRunProjectDir(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	run := domain.NewRun("test-1", "develop")
	run.ProjectDir = "/home/user/project"
	run.Start()

	err = store.CreateRun(ctx, run)
	require.NoError(t, err)

	got, err := store.GetRun(ctx, "test-1")
	require.NoError(t, err)
	assert.Equal(t, "/home/user/project", got.ProjectDir)
}

func TestCaptureStepMetadata(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	run := domain.NewRun("test-1", "develop")
	run.Start()
	store.CreateRun(ctx, run)

	exec := &domain.StepExecution{
		StepName:  "implement",
		Result:    "success",
		StartedAt: time.Now(),
	}
	err = store.SaveCapture(ctx, "test-1", exec)
	require.NoError(t, err)

	caps, err := store.GetCaptures(ctx, "test-1")
	require.NoError(t, err)
	require.Len(t, caps, 1)
	assert.Equal(t, "implement", caps[0].StepName)
	assert.Equal(t, "success", caps[0].Result)
}

func TestRunTitle(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Create a run with a title
	run := domain.NewRun("title-1", "develop")
	run.Title = "Add dark mode toggle"
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	got, err := store.GetRun(ctx, "title-1")
	require.NoError(t, err)
	assert.Equal(t, "Add dark mode toggle", got.Title)

	// Update title
	got.Title = "Updated title"
	require.NoError(t, store.UpdateRun(ctx, got))

	got2, err := store.GetRun(ctx, "title-1")
	require.NoError(t, err)
	assert.Equal(t, "Updated title", got2.Title)

	// Verify title shows up in ListRuns
	runs, err := store.ListRuns(ctx, time.Time{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, "Updated title", runs[0].Title)
}

func TestRunTitle_BackwardCompat(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Create a run without setting Title — simulates pre-migration rows
	run := domain.NewRun("notitle-1", "develop")
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	got, err := store.GetRun(ctx, "notitle-1")
	require.NoError(t, err)
	assert.Equal(t, "", got.Title)
}

func TestRunContainerID(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	run := domain.NewRun("cid-1", "develop")
	run.Start()
	run.ContainerID = "4647e7e70e3fabc123def456"

	err = store.CreateRun(ctx, run)
	require.NoError(t, err)

	got, err := store.GetRun(ctx, "cid-1")
	require.NoError(t, err)
	assert.Equal(t, "4647e7e70e3fabc123def456", got.ContainerID)

	// Test update preserves container ID
	got.ContainerID = "new-container-id"
	require.NoError(t, store.UpdateRun(ctx, got))

	got2, err := store.GetRun(ctx, "cid-1")
	require.NoError(t, err)
	assert.Equal(t, "new-container-id", got2.ContainerID)

	// Test ListRuns includes container ID
	runs, err := store.ListRuns(ctx, time.Time{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, "new-container-id", runs[0].ContainerID)
}

func TestRunContainerID_BackwardCompat(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	// Create a run without setting ContainerID — simulates pre-migration rows
	run := domain.NewRun("old-1", "develop")
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	got, err := store.GetRun(ctx, "old-1")
	require.NoError(t, err)
	assert.Equal(t, "", got.ContainerID)
}

func TestRunErrorMessage(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	run := domain.NewRun("err-1", "develop")
	run.Start()
	run.Fail("failed to start container: image not found")

	err = store.CreateRun(ctx, run)
	require.NoError(t, err)

	got, err := store.GetRun(ctx, "err-1")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateFailed, got.State)
	assert.Equal(t, "failed to start container: image not found", got.ErrorMessage)

	// Test update preserves error message
	got.ErrorMessage = "updated error"
	require.NoError(t, store.UpdateRun(ctx, got))

	got2, err := store.GetRun(ctx, "err-1")
	require.NoError(t, err)
	assert.Equal(t, "updated error", got2.ErrorMessage)
}

func TestRunErrorMessage_Truncation(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Build a message well over 1000 characters
	longMsg := ""
	for len(longMsg) < 5000 {
		longMsg += "error output line that keeps going and going. "
	}

	// Test truncation on CreateRun
	run := domain.NewRun("trunc-create", "develop")
	run.Start()
	run.Fail(longMsg)
	require.NoError(t, store.CreateRun(ctx, run))

	got, err := store.GetRun(ctx, "trunc-create")
	require.NoError(t, err)
	assert.LessOrEqual(t, len(got.ErrorMessage), 1020) // 1000 + "... (truncated)"
	assert.Contains(t, got.ErrorMessage, "... (truncated)")

	// Test truncation on UpdateRun
	run2 := domain.NewRun("trunc-update", "develop")
	run2.Start()
	require.NoError(t, store.CreateRun(ctx, run2))

	run2.Fail(longMsg)
	require.NoError(t, store.UpdateRun(ctx, run2))

	got2, err := store.GetRun(ctx, "trunc-update")
	require.NoError(t, err)
	assert.LessOrEqual(t, len(got2.ErrorMessage), 1020)
	assert.Contains(t, got2.ErrorMessage, "... (truncated)")

	// Short messages should NOT be truncated
	run3 := domain.NewRun("trunc-short", "develop")
	run3.Start()
	run3.Fail("short error")
	require.NoError(t, store.CreateRun(ctx, run3))

	got3, err := store.GetRun(ctx, "trunc-short")
	require.NoError(t, err)
	assert.Equal(t, "short error", got3.ErrorMessage)
}

func TestRunErrorMessageInList(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	run := domain.NewRun("err-list-1", "develop")
	run.Start()
	run.Fail("container crashed")
	require.NoError(t, store.CreateRun(ctx, run))

	runs, err := store.ListRuns(ctx, time.Time{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, "container crashed", runs[0].ErrorMessage)
}

func TestStore_ConcurrentWrites(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "concurrent.db")
	store, err := sqlite.NewStore(dbPath)
	require.NoError(t, err)
	defer store.Close()

	const n = 10
	ctx := context.Background()
	errs := make([]error, n)

	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("run-%d", i)
			run := domain.NewRun(id, "test-workflow")
			run.Start()
			if err := store.CreateRun(ctx, run); err != nil {
				errs[i] = err
				return
			}
			errs[i] = store.SaveCapture(ctx, id, &domain.StepExecution{
				StepName:  fmt.Sprintf("step-%d", i),
				StartedAt: time.Now(),
			})
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		assert.NoError(t, err, "goroutine %d failed", i)
	}

	runs, err := store.ListRuns(ctx, time.Time{})
	require.NoError(t, err)
	assert.Len(t, runs, n)
}

func TestListRunsByProject(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Create runs for two different projects
	for i, id := range []string{"proj-a-1", "proj-a-2"} {
		r := domain.NewRun(id, "develop")
		r.ProjectDir = "/home/user/project-a"
		r.StartedAt = time.Now().Add(time.Duration(i) * time.Minute)
		r.State = domain.RunStateRunning
		require.NoError(t, store.CreateRun(ctx, r))
	}
	rB := domain.NewRun("proj-b-1", "develop")
	rB.ProjectDir = "/home/user/project-b"
	rB.StartedAt = time.Now()
	rB.State = domain.RunStateRunning
	require.NoError(t, store.CreateRun(ctx, rB))

	// Filter by project-a
	runs, err := store.ListRunsByProject(ctx, "/home/user/project-a", time.Time{})
	require.NoError(t, err)
	assert.Len(t, runs, 2)
	for _, r := range runs {
		assert.Equal(t, "/home/user/project-a", r.ProjectDir)
	}

	// Filter by project-b
	runs, err = store.ListRunsByProject(ctx, "/home/user/project-b", time.Time{})
	require.NoError(t, err)
	assert.Len(t, runs, 1)
	assert.Equal(t, "proj-b-1", runs[0].ID)

	// Filter by nonexistent project
	runs, err = store.ListRunsByProject(ctx, "/nonexistent", time.Time{})
	require.NoError(t, err)
	assert.Empty(t, runs)
}

func TestListRecentRunsByProject(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Create 15 runs for project-a with increasing start times, plus one
	// run for a different project that should never appear.
	for i := 0; i < 15; i++ {
		r := domain.NewRun(fmt.Sprintf("proj-a-%d", i), "develop")
		r.ProjectDir = "/home/user/project-a"
		r.StartedAt = time.Now().Add(time.Duration(i) * time.Minute)
		r.State = domain.RunStateSucceeded
		require.NoError(t, store.CreateRun(ctx, r))
	}
	rB := domain.NewRun("proj-b-1", "develop")
	rB.ProjectDir = "/home/user/project-b"
	rB.StartedAt = time.Now().Add(time.Hour)
	rB.State = domain.RunStateSucceeded
	require.NoError(t, store.CreateRun(ctx, rB))

	runs, err := store.ListRecentRunsByProject(ctx, "/home/user/project-a", 10)
	require.NoError(t, err)
	require.Len(t, runs, 10)
	// Ordered most-recent-first: the highest index (latest StartedAt) comes first.
	assert.Equal(t, "proj-a-14", runs[0].ID)
	assert.Equal(t, "proj-a-5", runs[9].ID)
	for _, r := range runs {
		assert.Equal(t, "/home/user/project-a", r.ProjectDir)
	}

	// Fewer runs than the limit returns all of them.
	runs, err = store.ListRecentRunsByProject(ctx, "/home/user/project-b", 10)
	require.NoError(t, err)
	assert.Len(t, runs, 1)

	// Nonexistent project returns no runs.
	runs, err = store.ListRecentRunsByProject(ctx, "/nonexistent", 10)
	require.NoError(t, err)
	assert.Empty(t, runs)
}

func TestCountActiveRunsByProject(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	makeRun := func(id, projectDir string, state domain.RunState, isHost bool) {
		r := domain.NewRun(id, "develop")
		r.ProjectDir = projectDir
		r.State = state
		r.IsHost = isHost
		require.NoError(t, store.CreateRun(ctx, r))
	}

	makeRun("r1", "/home/user/project-a", domain.RunStatePending, false)
	makeRun("r2", "/home/user/project-a", domain.RunStateRunning, true)
	makeRun("r3", "/home/user/project-a", domain.RunStateSucceeded, false)
	makeRun("r4", "/home/user/project-a", domain.RunStateFailed, true)
	makeRun("r5", "/home/user/project-b", domain.RunStateRunning, false)
	makeRun("r6", "/home/user/project-a", domain.RunStateWaiting, true)
	makeRun("r7", "/home/user/project-a", domain.RunStateWaiting, false)

	// A run waiting at a poll step holds no slot: it is counted apart.
	waiting, err := store.CountWaitingRunsByProject(ctx, "/home/user/project-a", false)
	require.NoError(t, err)
	assert.Equal(t, 2, waiting)
	waiting, err = store.CountWaitingRunsByProject(ctx, "/home/user/project-a", true)
	require.NoError(t, err)
	assert.Equal(t, 1, waiting)
	waiting, err = store.CountWaitingRunsByProject(ctx, "/home/user/project-b", false)
	require.NoError(t, err)
	assert.Equal(t, 0, waiting)

	count, err := store.CountActiveRunsByProject(ctx, "/home/user/project-a", false)
	require.NoError(t, err)
	assert.Equal(t, 2, count)

	// hostOnly restricts to the one pending/running run with IsHost set.
	count, err = store.CountActiveRunsByProject(ctx, "/home/user/project-a", true)
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	count, err = store.CountActiveRunsByProject(ctx, "/home/user/project-b", false)
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	count, err = store.CountActiveRunsByProject(ctx, "/nonexistent", false)
	require.NoError(t, err)
	assert.Equal(t, 0, count)
}

func TestListProjects(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Empty store returns no projects
	projects, err := store.ListProjects(ctx)
	require.NoError(t, err)
	assert.Empty(t, projects)

	// Create runs for different projects, including worktree paths that should be excluded
	for _, tc := range []struct {
		id, project string
	}{
		{"r1", "/home/user/alpha"},
		{"r2", "/home/user/alpha"},
		{"r3", "/home/user/beta"},
		{"r4", ""},
		{"r5", "/home/user/alpha/.gitworktrees/cloche/run-abc"},
		{"r6", "/home/user/beta/.gitworktrees/cloche/run-xyz"},
	} {
		r := domain.NewRun(tc.id, "develop")
		r.ProjectDir = tc.project
		r.State = domain.RunStatePending
		require.NoError(t, store.CreateRun(ctx, r))
	}

	projects, err = store.ListProjects(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"/home/user/alpha", "/home/user/beta"}, projects)
}

func TestRunContainerKept(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Create a run with ContainerKept = false (default)
	run := domain.NewRun("kept-1", "develop")
	run.Start()
	run.ContainerID = "abc123"
	require.NoError(t, store.CreateRun(ctx, run))

	got, err := store.GetRun(ctx, "kept-1")
	require.NoError(t, err)
	assert.False(t, got.ContainerKept)

	// Update to mark container as kept
	got.ContainerKept = true
	require.NoError(t, store.UpdateRun(ctx, got))

	got2, err := store.GetRun(ctx, "kept-1")
	require.NoError(t, err)
	assert.True(t, got2.ContainerKept)

	// Verify ListRuns includes ContainerKept
	runs, err := store.ListRuns(ctx, time.Time{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.True(t, runs[0].ContainerKept)
}

func TestRunIsHost(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Create a host run
	run := domain.NewRun("host-1", "main")
	run.IsHost = true
	run.ProjectDir = "/project"
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	got, err := store.GetRun(ctx, "host-1")
	require.NoError(t, err)
	assert.True(t, got.IsHost)

	// Create a container run
	crun := domain.NewRun("container-1", "develop")
	crun.ProjectDir = "/project"
	crun.Start()
	require.NoError(t, store.CreateRun(ctx, crun))

	got2, err := store.GetRun(ctx, "container-1")
	require.NoError(t, err)
	assert.False(t, got2.IsHost)

	// Verify IsHost shows up in ListRuns
	runs, err := store.ListRuns(ctx, time.Time{})
	require.NoError(t, err)
	require.Len(t, runs, 2)

	hostFound := false
	containerFound := false
	for _, r := range runs {
		if r.ID == "host-1" {
			assert.True(t, r.IsHost)
			hostFound = true
		}
		if r.ID == "container-1" {
			assert.False(t, r.IsHost)
			containerFound = true
		}
	}
	assert.True(t, hostFound)
	assert.True(t, containerFound)

	// Verify IsHost shows up in ListRunsByProject
	projRuns, err := store.ListRunsByProject(ctx, "/project", time.Time{})
	require.NoError(t, err)
	require.Len(t, projRuns, 2)
	for _, r := range projRuns {
		if r.ID == "host-1" {
			assert.True(t, r.IsHost)
		}
	}

	// Test update preserves IsHost
	got.IsHost = false
	require.NoError(t, store.UpdateRun(ctx, got))
	got3, err := store.GetRun(ctx, "host-1")
	require.NoError(t, err)
	assert.False(t, got3.IsHost)
}

func TestRunIsHost_BackwardCompat(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Create a run without setting IsHost — simulates pre-migration rows
	run := domain.NewRun("old-1", "develop")
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	got, err := store.GetRun(ctx, "old-1")
	require.NoError(t, err)
	assert.False(t, got.IsHost)
}

func TestStore_FailStaleRuns(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Create runs in different states.
	pending := domain.NewRun("pending-1", "wf")
	require.NoError(t, store.CreateRun(ctx, pending))

	running := domain.NewRun("running-1", "wf")
	running.Start()
	require.NoError(t, store.CreateRun(ctx, running))

	succeeded := domain.NewRun("succeeded-1", "wf")
	succeeded.Start()
	succeeded.Complete(domain.RunStateSucceeded)
	require.NoError(t, store.CreateRun(ctx, succeeded))

	failed, err := store.FailStaleRuns(ctx)
	require.NoError(t, err)
	assert.Len(t, failed, 2) // both pending and running

	got, err := store.GetRun(ctx, "pending-1")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateFailed, got.State)
	assert.False(t, got.CompletedAt.IsZero(), "completed_at should be set")
	assert.Equal(t, "daemon restarted while run was active", got.ErrorMessage)

	gotRunning, err := store.GetRun(ctx, "running-1")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateFailed, gotRunning.State)
	assert.False(t, gotRunning.CompletedAt.IsZero(), "completed_at should be set")
	assert.Equal(t, "daemon restarted while run was active", gotRunning.ErrorMessage)

	// Succeeded runs should be untouched.
	gotSucceeded, err := store.GetRun(ctx, "succeeded-1")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, gotSucceeded.State)
}

// FailStaleRuns returns the runs it failed with what the startup sweep needs
// to release their task claims; parked runs are neither returned nor changed.
func TestStore_FailStaleRuns_ReturnsFailedRunsSkipsParked(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	auto := domain.NewRun("auto-1", "develop")
	auto.Start()
	auto.ProjectDir = "/work/alpha"
	auto.TaskID = "alpha-1"
	require.NoError(t, store.CreateRun(ctx, auto))

	manual := domain.NewRun("manual-1", "develop")
	manual.State = domain.RunStateWaiting
	manual.ProjectDir = "/work/beta"
	manual.TaskID = "beta-2"
	manual.UserInitiated = true
	require.NoError(t, store.CreateRun(ctx, manual))

	parked := domain.NewRun("parked-1", "develop")
	parked.State = domain.RunStateParked
	parked.ProjectDir = "/work/alpha"
	parked.TaskID = "alpha-9"
	require.NoError(t, store.CreateRun(ctx, parked))

	failed, err := store.FailStaleRuns(ctx)
	require.NoError(t, err)
	byID := map[string]*domain.Run{}
	for _, r := range failed {
		byID[r.ID] = r
	}
	require.Len(t, byID, 2)
	require.Contains(t, byID, "auto-1")
	require.Contains(t, byID, "manual-1")

	assert.Equal(t, "/work/alpha", byID["auto-1"].ProjectDir)
	assert.Equal(t, "alpha-1", byID["auto-1"].TaskID)
	assert.False(t, byID["auto-1"].UserInitiated)
	assert.Equal(t, domain.RunStateFailed, byID["auto-1"].State)
	assert.Equal(t, "daemon restarted while run was active", byID["auto-1"].ErrorMessage)

	assert.Equal(t, "/work/beta", byID["manual-1"].ProjectDir)
	assert.Equal(t, "beta-2", byID["manual-1"].TaskID)
	assert.True(t, byID["manual-1"].UserInitiated)

	gotParked, err := store.GetRun(ctx, "parked-1")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateParked, gotParked.State)
	assert.Empty(t, gotParked.ErrorMessage)

	// A second sweep finds nothing left to fail.
	again, err := store.FailStaleRuns(ctx)
	require.NoError(t, err)
	assert.Empty(t, again)
}

func TestStore_FailStaleAttempts(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Save a task so the foreign key constraint is satisfied.
	task := &domain.Task{ID: "task-1", ProjectDir: "/proj"}
	require.NoError(t, store.SaveTask(ctx, task))

	// Create attempts in different states.
	running := domain.NewAttempt("task-1") // result = 'running'
	require.NoError(t, store.SaveAttempt(ctx, running))

	succeeded := domain.NewAttempt("task-1")
	succeeded.Complete(domain.AttemptResultSucceeded)
	require.NoError(t, store.SaveAttempt(ctx, succeeded))

	failed := domain.NewAttempt("task-1")
	failed.Complete(domain.AttemptResultFailed)
	require.NoError(t, store.SaveAttempt(ctx, failed))

	n, err := store.FailStaleAttempts(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n) // only the running attempt

	got, err := store.GetAttempt(ctx, running.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AttemptResultFailed, got.Result)
	assert.False(t, got.EndedAt.IsZero(), "ended_at should be set")

	// Succeeded and failed attempts should be untouched.
	gotSucceeded, err := store.GetAttempt(ctx, succeeded.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AttemptResultSucceeded, gotSucceeded.Result)

	gotFailed, err := store.GetAttempt(ctx, failed.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AttemptResultFailed, gotFailed.Result)
}

func TestLogFiles_SaveAndGet(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Create a run first (foreign key)
	run := domain.NewRun("log-run-1", "develop")
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	now := time.Now().Truncate(time.Second)

	// Save log file entries
	entries := []*ports.LogFileEntry{
		{RunID: "log-run-1", FileType: "full", FilePath: "/tmp/output/full.log", FileSize: 1024, CreatedAt: now},
		{RunID: "log-run-1", StepName: "build", FileType: "script", FilePath: "/tmp/output/build.log", FileSize: 512, CreatedAt: now},
		{RunID: "log-run-1", StepName: "build", FileType: "llm", FilePath: "/tmp/output/llm-build.log", FileSize: 2048, CreatedAt: now},
		{RunID: "log-run-1", StepName: "test", FileType: "script", FilePath: "/tmp/output/test.log", FileSize: 256, CreatedAt: now},
	}
	for _, e := range entries {
		require.NoError(t, store.SaveLogFile(ctx, e))
	}

	// GetLogFiles returns all entries for a run
	all, err := store.GetLogFiles(ctx, "log-run-1")
	require.NoError(t, err)
	assert.Len(t, all, 4)

	// GetLogFilesByStep returns entries for a specific step
	buildLogs, err := store.GetLogFilesByStep(ctx, "log-run-1", "build")
	require.NoError(t, err)
	assert.Len(t, buildLogs, 2)
	for _, lf := range buildLogs {
		assert.Equal(t, "build", lf.StepName)
	}

	// GetLogFileByType returns entries of a specific type
	llmLogs, err := store.GetLogFileByType(ctx, "log-run-1", "llm")
	require.NoError(t, err)
	assert.Len(t, llmLogs, 1)
	assert.Equal(t, "llm", llmLogs[0].FileType)
	assert.Equal(t, "build", llmLogs[0].StepName)

	// GetLogFileByType for "full"
	fullLogs, err := store.GetLogFileByType(ctx, "log-run-1", "full")
	require.NoError(t, err)
	assert.Len(t, fullLogs, 1)
	assert.Equal(t, "full", fullLogs[0].FileType)
	assert.Equal(t, int64(1024), fullLogs[0].FileSize)
}

func TestRunParentRunID(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Create a host (parent) run
	parent := domain.NewRun("host-run-1", "main")
	parent.IsHost = true
	parent.ProjectDir = "/project"
	parent.Start()
	require.NoError(t, store.CreateRun(ctx, parent))

	// Create child runs with ParentRunID set
	child1 := domain.NewRun("child-1", "develop")
	child1.ProjectDir = "/project"
	child1.ParentRunID = "host-run-1"
	child1.StartedAt = time.Now()
	child1.State = domain.RunStateRunning
	require.NoError(t, store.CreateRun(ctx, child1))

	child2 := domain.NewRun("child-2", "develop")
	child2.ProjectDir = "/project"
	child2.ParentRunID = "host-run-1"
	child2.StartedAt = time.Now().Add(time.Second)
	child2.State = domain.RunStateSucceeded
	require.NoError(t, store.CreateRun(ctx, child2))

	// Verify ParentRunID is persisted via GetRun
	got, err := store.GetRun(ctx, "child-1")
	require.NoError(t, err)
	assert.Equal(t, "host-run-1", got.ParentRunID)

	// Verify parent has no ParentRunID
	gotParent, err := store.GetRun(ctx, "host-run-1")
	require.NoError(t, err)
	assert.Equal(t, "", gotParent.ParentRunID)

	// ListChildRuns returns only children of the given parent
	children, err := store.ListChildRuns(ctx, "host-run-1")
	require.NoError(t, err)
	assert.Len(t, children, 2)
	assert.Equal(t, "child-1", children[0].ID)
	assert.Equal(t, "child-2", children[1].ID)

	// ListChildRuns for a non-parent returns empty
	noChildren, err := store.ListChildRuns(ctx, "child-1")
	require.NoError(t, err)
	assert.Empty(t, noChildren)

	// Verify ParentRunID shows up in ListRuns
	runs, err := store.ListRuns(ctx, time.Time{})
	require.NoError(t, err)
	for _, r := range runs {
		if r.ID == "child-1" || r.ID == "child-2" {
			assert.Equal(t, "host-run-1", r.ParentRunID)
		}
		if r.ID == "host-run-1" {
			assert.Equal(t, "", r.ParentRunID)
		}
	}

	// Test update preserves ParentRunID
	got.ParentRunID = "new-parent"
	require.NoError(t, store.UpdateRun(ctx, got))
	got2, err := store.GetRun(ctx, "child-1")
	require.NoError(t, err)
	assert.Equal(t, "new-parent", got2.ParentRunID)
}

func TestRunParentRunID_BackwardCompat(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Create a run without setting ParentRunID — simulates pre-migration rows
	run := domain.NewRun("old-1", "develop")
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	got, err := store.GetRun(ctx, "old-1")
	require.NoError(t, err)
	assert.Equal(t, "", got.ParentRunID)
}

func TestLogFiles_EmptyResults(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// No entries yet
	files, err := store.GetLogFiles(ctx, "nonexistent")
	require.NoError(t, err)
	assert.Empty(t, files)

	files, err = store.GetLogFilesByStep(ctx, "nonexistent", "build")
	require.NoError(t, err)
	assert.Empty(t, files)

	files, err = store.GetLogFileByType(ctx, "nonexistent", "llm")
	require.NoError(t, err)
	assert.Empty(t, files)
}

func TestListRunsSortRunningFirst(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now()

	// Create runs: oldest running, middle succeeded, newest failed
	runs := []struct {
		id    string
		state domain.RunState
		start time.Time
	}{
		{"old-running", domain.RunStateRunning, now.Add(-10 * time.Minute)},
		{"mid-succeeded", domain.RunStateSucceeded, now.Add(-5 * time.Minute)},
		{"new-failed", domain.RunStateFailed, now.Add(-1 * time.Minute)},
		{"new-running", domain.RunStateRunning, now.Add(-2 * time.Minute)},
	}

	for _, tc := range runs {
		r := domain.NewRun(tc.id, "develop")
		r.State = tc.state
		r.StartedAt = tc.start
		r.ProjectDir = "/test/project"
		if tc.state != domain.RunStateRunning {
			r.CompletedAt = tc.start.Add(time.Minute)
		}
		require.NoError(t, store.CreateRun(ctx, r))
	}

	// ListRuns: running runs first (by recency), then non-running by recency
	listed, err := store.ListRuns(ctx, time.Time{})
	require.NoError(t, err)
	require.Len(t, listed, 4)
	assert.Equal(t, "new-running", listed[0].ID)   // running, more recent
	assert.Equal(t, "old-running", listed[1].ID)   // running, older
	assert.Equal(t, "new-failed", listed[2].ID)    // non-running, most recent
	assert.Equal(t, "mid-succeeded", listed[3].ID) // non-running, older

	// ListRunsByProject: same ordering
	listed, err = store.ListRunsByProject(ctx, "/test/project", time.Time{})
	require.NoError(t, err)
	require.Len(t, listed, 4)
	assert.Equal(t, "new-running", listed[0].ID)
	assert.Equal(t, "old-running", listed[1].ID)
	assert.Equal(t, "new-failed", listed[2].ID)
	assert.Equal(t, "mid-succeeded", listed[3].ID)

	// ListRuns with since filter: same ordering
	listed, err = store.ListRuns(ctx, now.Add(-6*time.Minute))
	require.NoError(t, err)
	require.Len(t, listed, 3) // excludes old-running (started 10min ago)
	assert.Equal(t, "new-running", listed[0].ID)
	assert.Equal(t, "new-failed", listed[1].ID)
	assert.Equal(t, "mid-succeeded", listed[2].ID)
}

func TestListRunsFiltered_ByState(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	for _, tc := range []struct {
		id    string
		state domain.RunState
	}{
		{"r1", domain.RunStateRunning},
		{"r2", domain.RunStateSucceeded},
		{"r3", domain.RunStateFailed},
		{"r4", domain.RunStateRunning},
	} {
		r := domain.NewRun(tc.id, "develop")
		r.State = tc.state
		r.StartedAt = time.Now()
		require.NoError(t, store.CreateRun(ctx, r))
	}

	runs, err := store.ListRunsFiltered(ctx, domain.RunListFilter{State: domain.RunStateRunning})
	require.NoError(t, err)
	assert.Len(t, runs, 2)
	for _, r := range runs {
		assert.Equal(t, domain.RunStateRunning, r.State)
	}

	runs, err = store.ListRunsFiltered(ctx, domain.RunListFilter{State: domain.RunStateFailed})
	require.NoError(t, err)
	assert.Len(t, runs, 1)
	assert.Equal(t, "r3", runs[0].ID)
}

func TestListRunsFiltered_ByProject(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	for _, tc := range []struct {
		id, project string
	}{
		{"r1", "/proj-a"},
		{"r2", "/proj-a"},
		{"r3", "/proj-b"},
	} {
		r := domain.NewRun(tc.id, "develop")
		r.ProjectDir = tc.project
		r.StartedAt = time.Now()
		require.NoError(t, store.CreateRun(ctx, r))
	}

	runs, err := store.ListRunsFiltered(ctx, domain.RunListFilter{ProjectDir: "/proj-a"})
	require.NoError(t, err)
	assert.Len(t, runs, 2)
	for _, r := range runs {
		assert.Equal(t, "/proj-a", r.ProjectDir)
	}
}

func TestListRunsFiltered_ByTaskID(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	for _, tc := range []struct {
		id, taskID string
	}{
		{"r1", "TASK-1"},
		{"r2", "TASK-1"},
		{"r3", "TASK-2"},
		{"r4", ""},
	} {
		r := domain.NewRun(tc.id, "develop")
		r.TaskID = tc.taskID
		r.StartedAt = time.Now()
		require.NoError(t, store.CreateRun(ctx, r))
	}

	runs, err := store.ListRunsFiltered(ctx, domain.RunListFilter{TaskID: "TASK-1"})
	require.NoError(t, err)
	assert.Len(t, runs, 2)
	for _, r := range runs {
		assert.Equal(t, "TASK-1", r.TaskID)
	}
}

func TestListRunsFiltered_WithLimit(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	for i := 0; i < 10; i++ {
		r := domain.NewRun(fmt.Sprintf("r-%d", i), "develop")
		r.StartedAt = time.Now().Add(time.Duration(i) * time.Minute)
		require.NoError(t, store.CreateRun(ctx, r))
	}

	runs, err := store.ListRunsFiltered(ctx, domain.RunListFilter{Limit: 3})
	require.NoError(t, err)
	assert.Len(t, runs, 3)
}

func TestListRunsFiltered_CombinedFilters(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	for i, tc := range []struct {
		id, project, taskID string
		state               domain.RunState
	}{
		{"r1", "/proj-a", "TASK-1", domain.RunStateRunning},
		{"r2", "/proj-a", "TASK-1", domain.RunStateSucceeded},
		{"r3", "/proj-a", "TASK-2", domain.RunStateRunning},
		{"r4", "/proj-b", "TASK-1", domain.RunStateRunning},
	} {
		r := domain.NewRun(tc.id, "develop")
		r.ProjectDir = tc.project
		r.TaskID = tc.taskID
		r.State = tc.state
		r.StartedAt = time.Now().Add(time.Duration(i) * time.Minute)
		require.NoError(t, store.CreateRun(ctx, r))
	}

	// Filter by project + state
	runs, err := store.ListRunsFiltered(ctx, domain.RunListFilter{
		ProjectDir: "/proj-a",
		State:      domain.RunStateRunning,
	})
	require.NoError(t, err)
	assert.Len(t, runs, 2)
	for _, r := range runs {
		assert.Equal(t, "/proj-a", r.ProjectDir)
		assert.Equal(t, domain.RunStateRunning, r.State)
	}

	// Filter by project + task + state
	runs, err = store.ListRunsFiltered(ctx, domain.RunListFilter{
		ProjectDir: "/proj-a",
		TaskID:     "TASK-1",
		State:      domain.RunStateRunning,
	})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, "r1", runs[0].ID)

	// Filter with limit
	runs, err = store.ListRunsFiltered(ctx, domain.RunListFilter{
		ProjectDir: "/proj-a",
		Limit:      1,
	})
	require.NoError(t, err)
	assert.Len(t, runs, 1)
}

func TestListRunsFiltered_SinceUsesCompletedAt(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	// Run completed 2 hours ago — should be excluded
	old := domain.NewRun("old", "develop")
	old.StartedAt = time.Now().Add(-3 * time.Hour)
	old.CompletedAt = time.Now().Add(-2 * time.Hour)
	old.State = domain.RunStateSucceeded
	require.NoError(t, store.CreateRun(ctx, old))
	require.NoError(t, store.UpdateRun(ctx, old))

	// Run completed 30 minutes ago — should be included
	recent := domain.NewRun("recent", "develop")
	recent.StartedAt = time.Now().Add(-1 * time.Hour)
	recent.CompletedAt = time.Now().Add(-30 * time.Minute)
	recent.State = domain.RunStateSucceeded
	require.NoError(t, store.CreateRun(ctx, recent))
	require.NoError(t, store.UpdateRun(ctx, recent))

	// Currently running — should be included (no completed_at)
	active := domain.NewRun("active", "develop")
	active.StartedAt = time.Now().Add(-2 * time.Hour)
	active.State = domain.RunStateRunning
	require.NoError(t, store.CreateRun(ctx, active))
	require.NoError(t, store.UpdateRun(ctx, active))

	since := time.Now().Add(-1 * time.Hour)
	runs, err := store.ListRunsFiltered(ctx, domain.RunListFilter{Since: since})
	require.NoError(t, err)
	assert.Len(t, runs, 2)

	ids := map[string]bool{}
	for _, r := range runs {
		ids[r.ID] = true
	}
	assert.True(t, ids["recent"], "recent completed run should be included")
	assert.True(t, ids["active"], "active run should be included")
	assert.False(t, ids["old"], "old completed run should be excluded")
}

func TestListDoneRunsByProject_OrdersNewestFirstAndExcludesNonTerminal(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	base := time.Now()

	mk := func(id string, state domain.RunState, completedAt time.Time) {
		r := domain.NewRun(id, "develop")
		r.ProjectDir = "/proj"
		r.State = state
		r.StartedAt = completedAt.Add(-time.Minute)
		r.CompletedAt = completedAt
		require.NoError(t, store.CreateRun(ctx, r))
	}
	mk("oldest", domain.RunStateSucceeded, base.Add(-3*time.Hour))
	mk("middle", domain.RunStateFailed, base.Add(-2*time.Hour))
	mk("newest", domain.RunStateCancelled, base.Add(-1*time.Hour))

	// Not terminal: excluded regardless of completed_at.
	running := domain.NewRun("still-running", "develop")
	running.ProjectDir = "/proj"
	running.State = domain.RunStateRunning
	running.StartedAt = base.Add(-30 * time.Minute)
	require.NoError(t, store.CreateRun(ctx, running))

	// A child run and a list-tasks run: excluded even though terminal.
	child := domain.NewRun("child", "develop")
	child.ProjectDir = "/proj"
	child.State = domain.RunStateSucceeded
	child.StartedAt = base.Add(-90 * time.Minute)
	child.CompletedAt = base.Add(-80 * time.Minute)
	child.ParentRunID = "some-host-run"
	require.NoError(t, store.CreateRun(ctx, child))

	listTasks := domain.NewRun("lt", "list-tasks")
	listTasks.ProjectDir = "/proj"
	listTasks.State = domain.RunStateSucceeded
	listTasks.StartedAt = base.Add(-70 * time.Minute)
	listTasks.CompletedAt = base.Add(-60 * time.Minute)
	require.NoError(t, store.CreateRun(ctx, listTasks))

	runs, err := store.ListDoneRunsByProject(ctx, "/proj", time.Time{}, 0)
	require.NoError(t, err)
	require.Len(t, runs, 3)
	assert.Equal(t, []string{"newest", "middle", "oldest"}, []string{runs[0].ID, runs[1].ID, runs[2].ID})
}

func TestListDoneRunsByProject_BeforeAndLimit(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	base := time.Now()

	var completedAts []time.Time
	for i := 0; i < 5; i++ {
		completedAt := base.Add(-time.Duration(i) * time.Hour)
		completedAts = append(completedAts, completedAt)
		r := domain.NewRun(fmt.Sprintf("r%d", i), "develop")
		r.ProjectDir = "/proj"
		r.State = domain.RunStateSucceeded
		r.StartedAt = completedAt.Add(-time.Minute)
		r.CompletedAt = completedAt
		require.NoError(t, store.CreateRun(ctx, r))
	}

	page, err := store.ListDoneRunsByProject(ctx, "/proj", time.Time{}, 2)
	require.NoError(t, err)
	require.Len(t, page, 2)
	assert.Equal(t, []string{"r0", "r1"}, []string{page[0].ID, page[1].ID})

	// before is inclusive, so paging strictly past r1 means querying up to
	// and including it and skipping the first row — the caller's job (see
	// handler_task_stack.go's fetchDonePage), not this method's.
	next, err := store.ListDoneRunsByProject(ctx, "/proj", page[1].CompletedAt, 3)
	require.NoError(t, err)
	require.Len(t, next, 3)
	assert.Equal(t, []string{"r1", "r2", "r3"}, []string{next[0].ID, next[1].ID, next[2].ID})
}

func TestTaskStore_SaveAndGet(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	task := &domain.Task{
		ID:         "task-1",
		Title:      "Fix the widget",
		Source:     domain.TaskSourceExternal,
		ProjectDir: "/home/user/project",
		CreatedAt:  now,
	}
	require.NoError(t, store.SaveTask(ctx, task))

	got, err := store.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, "task-1", got.ID)
	assert.Equal(t, "Fix the widget", got.Title)
	assert.Equal(t, domain.TaskSourceExternal, got.Source)
	assert.Equal(t, "/home/user/project", got.ProjectDir)
	assert.Equal(t, now, got.CreatedAt)
	assert.Empty(t, got.Attempts)
	assert.Equal(t, domain.TaskStatusPending, got.Status)
}

func TestTaskStore_GetNotFound(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	_, err = store.GetTask(context.Background(), "nonexistent")
	assert.Error(t, err)
}

func TestTaskStore_ListTasks(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now().Truncate(time.Second)

	for _, tc := range []struct {
		id, project string
	}{
		{"t1", "/proj-a"},
		{"t2", "/proj-a"},
		{"t3", "/proj-b"},
	} {
		require.NoError(t, store.SaveTask(ctx, &domain.Task{
			ID:         tc.id,
			Title:      "Task " + tc.id,
			Source:     domain.TaskSourceExternal,
			ProjectDir: tc.project,
			CreatedAt:  now,
		}))
	}

	// Filter by project
	tasks, err := store.ListTasks(ctx, "/proj-a")
	require.NoError(t, err)
	assert.Len(t, tasks, 2)
	for _, t2 := range tasks {
		assert.Equal(t, "/proj-a", t2.ProjectDir)
	}

	// All tasks (empty projectDir)
	all, err := store.ListTasks(ctx, "")
	require.NoError(t, err)
	assert.Len(t, all, 3)
}

func TestTaskStore_SaveUpdates(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now().Truncate(time.Second)

	task := &domain.Task{
		ID:        "upd-1",
		Title:     "Original",
		Source:    domain.TaskSourceUserInitiated,
		CreatedAt: now,
	}
	require.NoError(t, store.SaveTask(ctx, task))

	task.Title = "Updated"
	require.NoError(t, store.SaveTask(ctx, task))

	got, err := store.GetTask(ctx, "upd-1")
	require.NoError(t, err)
	assert.Equal(t, "Updated", got.Title)
}

func TestAttemptStore_SaveAndGet(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now().Truncate(time.Second)

	// Create a task first (foreign key)
	require.NoError(t, store.SaveTask(ctx, &domain.Task{
		ID:        "task-a",
		Title:     "Task A",
		Source:    domain.TaskSourceExternal,
		CreatedAt: now,
	}))

	attempt := &domain.Attempt{
		ID:        "att-1",
		TaskID:    "task-a",
		StartedAt: now,
		Result:    domain.AttemptResultRunning,
	}
	require.NoError(t, store.SaveAttempt(ctx, attempt))

	got, err := store.GetAttempt(ctx, "att-1")
	require.NoError(t, err)
	assert.Equal(t, "att-1", got.ID)
	assert.Equal(t, "task-a", got.TaskID)
	assert.Equal(t, domain.AttemptResultRunning, got.Result)
	assert.True(t, got.EndedAt.IsZero())
}

func TestAttemptStore_GetNotFound(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	_, err = store.GetAttempt(context.Background(), "nonexistent")
	assert.Error(t, err)
}

func TestAttemptStore_ListAttempts(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now().Truncate(time.Second)

	require.NoError(t, store.SaveTask(ctx, &domain.Task{
		ID:        "task-list",
		Title:     "List Task",
		Source:    domain.TaskSourceExternal,
		CreatedAt: now,
	}))

	for i, id := range []string{"a1", "a2", "a3"} {
		require.NoError(t, store.SaveAttempt(ctx, &domain.Attempt{
			ID:        id,
			TaskID:    "task-list",
			StartedAt: now.Add(time.Duration(i) * time.Minute),
			Result:    domain.AttemptResultRunning,
		}))
	}

	attempts, err := store.ListAttempts(ctx, "task-list")
	require.NoError(t, err)
	assert.Len(t, attempts, 3)
	assert.Equal(t, "a1", attempts[0].ID)
	assert.Equal(t, "a3", attempts[2].ID)
}

func TestAttemptStore_SaveUpdatesResult(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now().Truncate(time.Second)

	require.NoError(t, store.SaveTask(ctx, &domain.Task{
		ID:        "task-upd",
		Title:     "Task",
		Source:    domain.TaskSourceExternal,
		CreatedAt: now,
	}))

	attempt := &domain.Attempt{
		ID:        "att-upd",
		TaskID:    "task-upd",
		StartedAt: now,
		Result:    domain.AttemptResultRunning,
	}
	require.NoError(t, store.SaveAttempt(ctx, attempt))

	attempt.Complete(domain.AttemptResultSucceeded)
	require.NoError(t, store.SaveAttempt(ctx, attempt))

	got, err := store.GetAttempt(ctx, "att-upd")
	require.NoError(t, err)
	assert.Equal(t, domain.AttemptResultSucceeded, got.Result)
	assert.False(t, got.EndedAt.IsZero())
}

func TestGetTask_PopulatesAttempts(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now().Truncate(time.Second)

	require.NoError(t, store.SaveTask(ctx, &domain.Task{
		ID:        "task-with-attempts",
		Title:     "Task",
		Source:    domain.TaskSourceExternal,
		CreatedAt: now,
	}))

	require.NoError(t, store.SaveAttempt(ctx, &domain.Attempt{
		ID:        "att-x",
		TaskID:    "task-with-attempts",
		StartedAt: now,
		Result:    domain.AttemptResultFailed,
	}))
	require.NoError(t, store.SaveAttempt(ctx, &domain.Attempt{
		ID:        "att-y",
		TaskID:    "task-with-attempts",
		StartedAt: now.Add(time.Minute),
		Result:    domain.AttemptResultSucceeded,
	}))

	got, err := store.GetTask(ctx, "task-with-attempts")
	require.NoError(t, err)
	assert.Len(t, got.Attempts, 2)
	assert.Equal(t, domain.TaskStatusSucceeded, got.Status)
}

func TestAttemptLogs_SaveAndGet(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now().Truncate(time.Second)

	// Create task and attempt first (foreign keys)
	require.NoError(t, store.SaveTask(ctx, &domain.Task{
		ID:        "task-log",
		Title:     "Log task",
		Source:    domain.TaskSourceExternal,
		CreatedAt: now,
	}))
	require.NoError(t, store.SaveAttempt(ctx, &domain.Attempt{
		ID:        "att-log",
		TaskID:    "task-log",
		StartedAt: now,
		Result:    domain.AttemptResultRunning,
	}))

	entries := []*ports.AttemptLogEntry{
		{AttemptID: "att-log", TaskID: "task-log", FileType: "full", FilePath: "/logs/full.log", FileSize: 2048, CreatedAt: now},
		{AttemptID: "att-log", TaskID: "task-log", FileType: "script", FilePath: "/logs/step.log", FileSize: 512, CreatedAt: now},
	}
	for _, e := range entries {
		require.NoError(t, store.SaveAttemptLog(ctx, e))
	}

	logs, err := store.GetAttemptLogs(ctx, "att-log")
	require.NoError(t, err)
	assert.Len(t, logs, 2)
	assert.Equal(t, "att-log", logs[0].AttemptID)
	assert.Equal(t, "task-log", logs[0].TaskID)
	assert.Equal(t, "full", logs[0].FileType)
	assert.Equal(t, int64(2048), logs[0].FileSize)
}

func TestAttemptLogs_EmptyResults(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	logs, err := store.GetAttemptLogs(context.Background(), "nonexistent")
	require.NoError(t, err)
	assert.Empty(t, logs)
}

func TestSaveCapture_WithTokenUsage(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	run := domain.NewRun("usage-1", "develop")
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	exec := &domain.StepExecution{
		StepName:    "implement",
		Result:      "success",
		StartedAt:   time.Now().Add(-time.Minute),
		CompletedAt: time.Now(),
		Usage: &domain.TokenUsage{
			InputTokens:  1234,
			OutputTokens: 567,
			AgentName:    "claude",
		},
	}
	require.NoError(t, store.SaveCapture(ctx, "usage-1", exec))

	caps, err := store.GetCaptures(ctx, "usage-1")
	require.NoError(t, err)
	require.Len(t, caps, 1)
	require.NotNil(t, caps[0].Usage)
	assert.Equal(t, int64(1234), caps[0].Usage.InputTokens)
	assert.Equal(t, int64(567), caps[0].Usage.OutputTokens)
	assert.Equal(t, "claude", caps[0].Usage.AgentName)
}

func TestSaveCapture_NilUsage(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	run := domain.NewRun("nousage-1", "develop")
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	exec := &domain.StepExecution{
		StepName:  "build",
		Result:    "success",
		StartedAt: time.Now(),
	}
	require.NoError(t, store.SaveCapture(ctx, "nousage-1", exec))

	caps, err := store.GetCaptures(ctx, "nousage-1")
	require.NoError(t, err)
	require.Len(t, caps, 1)
	assert.Nil(t, caps[0].Usage)
}

func TestQueryUsage_Basic(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now()

	// Create runs with captures
	for _, tc := range []struct {
		runID, project, agent string
		input, output         int64
	}{
		{"r1", "/proj-a", "claude", 1000, 500},
		{"r2", "/proj-a", "claude", 2000, 800},
		{"r3", "/proj-a", "codex", 300, 100},
		{"r4", "/proj-b", "claude", 5000, 2000},
	} {
		r := domain.NewRun(tc.runID, "develop")
		r.ProjectDir = tc.project
		r.StartedAt = now.Add(-time.Hour)
		r.State = domain.RunStateSucceeded
		require.NoError(t, store.CreateRun(ctx, r))
		require.NoError(t, store.SaveCapture(ctx, tc.runID, &domain.StepExecution{
			StepName:    "implement",
			Result:      "success",
			StartedAt:   now.Add(-30 * time.Minute),
			CompletedAt: now.Add(-time.Minute),
			Usage: &domain.TokenUsage{
				InputTokens:  tc.input,
				OutputTokens: tc.output,
				AgentName:    tc.agent,
			},
		}))
	}

	// Query all agents for proj-a
	summaries, err := store.QueryUsage(ctx, ports.UsageQuery{
		ProjectDir: "/proj-a",
		Since:      now.Add(-2 * time.Hour),
		Until:      now,
	})
	require.NoError(t, err)
	require.Len(t, summaries, 2) // claude and codex

	byAgent := make(map[string]domain.UsageSummary)
	for _, s := range summaries {
		byAgent[s.AgentName] = s
	}

	claude := byAgent["claude"]
	assert.Equal(t, int64(3000), claude.InputTokens)
	assert.Equal(t, int64(1300), claude.OutputTokens)
	assert.Equal(t, int64(4300), claude.TotalTokens)
	assert.Equal(t, int64(7200), claude.WindowSeconds)
	assert.InDelta(t, float64(4300)/2.0, claude.BurnRate, 1.0)

	codex := byAgent["codex"]
	assert.Equal(t, int64(300), codex.InputTokens)
	assert.Equal(t, int64(100), codex.OutputTokens)
	assert.Equal(t, int64(400), codex.TotalTokens)
}

func TestQueryUsage_FilterByAgent(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now()

	run := domain.NewRun("r1", "develop")
	run.ProjectDir = "/proj"
	run.State = domain.RunStateSucceeded
	require.NoError(t, store.CreateRun(ctx, run))

	for _, tc := range []struct {
		agent string
		input int64
	}{
		{"claude", 1000},
		{"codex", 2000},
	} {
		require.NoError(t, store.SaveCapture(ctx, "r1", &domain.StepExecution{
			StepName:    tc.agent + "-step",
			Result:      "success",
			StartedAt:   now.Add(-30 * time.Minute),
			CompletedAt: now.Add(-time.Minute),
			Usage:       &domain.TokenUsage{InputTokens: tc.input, AgentName: tc.agent},
		}))
	}

	summaries, err := store.QueryUsage(ctx, ports.UsageQuery{
		AgentName: "claude",
		Since:     now.Add(-time.Hour),
	})
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	assert.Equal(t, "claude", summaries[0].AgentName)
	assert.Equal(t, int64(1000), summaries[0].InputTokens)
}

func TestQueryUsage_Empty(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	summaries, err := store.QueryUsage(context.Background(), ports.UsageQuery{})
	require.NoError(t, err)
	assert.Empty(t, summaries)
}

func TestQueryUsage_ZeroWindowNoBurnRate(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now()

	run := domain.NewRun("r1", "develop")
	run.State = domain.RunStateSucceeded
	require.NoError(t, store.CreateRun(ctx, run))
	require.NoError(t, store.SaveCapture(ctx, "r1", &domain.StepExecution{
		StepName:    "step",
		Result:      "success",
		StartedAt:   now.Add(-time.Minute),
		CompletedAt: now,
		Usage:       &domain.TokenUsage{InputTokens: 100, OutputTokens: 50, AgentName: "claude"},
	}))

	// No Since/Until — window is 0, BurnRate should be 0
	summaries, err := store.QueryUsage(ctx, ports.UsageQuery{})
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	assert.Equal(t, int64(0), summaries[0].WindowSeconds)
	assert.Equal(t, float64(0), summaries[0].BurnRate)
	assert.Equal(t, int64(150), summaries[0].TotalTokens)
}

// TestQueryUsage_InFlightStepContributesToBurnRate verifies the fix for the
// "Burn N/hr reads 0 while steps are running" bug: a step with no completed
// capture yet, but a running total recorded via UpdateStreamingUsage, should
// contribute to QueryUsage's totals and burn rate immediately rather than
// only once it completes.
func TestQueryUsage_InFlightStepContributesToBurnRate(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now()

	run := domain.NewRun("r-inflight", "develop")
	run.ProjectDir = "/proj"
	run.State = domain.RunStateRunning
	require.NoError(t, store.CreateRun(ctx, run))
	require.NoError(t, store.SaveCapture(ctx, "r-inflight", &domain.StepExecution{
		StepName:  "implement",
		StartedAt: now.Add(-5 * time.Minute),
	}))

	require.NoError(t, store.UpdateStreamingUsage(ctx, "r-inflight", "implement", "/proj",
		&domain.TokenUsage{InputTokens: 3000, OutputTokens: 700, AgentName: "claude"},
		now.Add(-5*time.Minute)))

	summaries, err := store.QueryUsage(ctx, ports.UsageQuery{
		ProjectDir: "/proj",
		Since:      now.Add(-time.Hour),
		Until:      now,
	})
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	assert.Equal(t, "claude", summaries[0].AgentName)
	assert.Equal(t, int64(3700), summaries[0].TotalTokens)
	assert.True(t, summaries[0].InFlight)
	assert.Greater(t, summaries[0].BurnRate, float64(0))
}

// TestQueryUsage_CompletedUsageSupersedesStreamedExactlyOnce verifies that
// once a step's final usage is persisted (via SaveCapture) and its streaming
// entry cleared (via ClearStreamingUsage — what recordStepComplete does on
// the daemon side), QueryUsage reflects only the persisted total: the
// in-flight figure is superseded exactly once, never added on top of it.
func TestQueryUsage_CompletedUsageSupersedesStreamedExactlyOnce(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now()

	run := domain.NewRun("r-settle", "develop")
	run.ProjectDir = "/proj"
	run.State = domain.RunStateRunning
	require.NoError(t, store.CreateRun(ctx, run))
	require.NoError(t, store.SaveCapture(ctx, "r-settle", &domain.StepExecution{
		StepName:  "implement",
		StartedAt: now.Add(-5 * time.Minute),
	}))
	require.NoError(t, store.UpdateStreamingUsage(ctx, "r-settle", "implement", "/proj",
		&domain.TokenUsage{InputTokens: 3000, OutputTokens: 700, AgentName: "claude"},
		now.Add(-5*time.Minute)))

	// Step completes: its final, settled usage is saved and the streaming
	// entry is cleared — mirroring recordStepComplete in the grpc server.
	require.NoError(t, store.SaveCapture(ctx, "r-settle", &domain.StepExecution{
		StepName:    "implement",
		Result:      "success",
		CompletedAt: now,
		Usage:       &domain.TokenUsage{InputTokens: 3200, OutputTokens: 750, AgentName: "claude"},
	}))
	require.NoError(t, store.ClearStreamingUsage(ctx, "r-settle", "implement"))

	summaries, err := store.QueryUsage(ctx, ports.UsageQuery{
		ProjectDir: "/proj",
		Since:      now.Add(-time.Hour),
		Until:      now,
	})
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	assert.Equal(t, int64(3950), summaries[0].TotalTokens, "final usage should supersede the streamed total, not add to it")
	assert.False(t, summaries[0].InFlight)

	usage, err := store.GetStreamingUsage(ctx, "r-settle")
	require.NoError(t, err)
	assert.Empty(t, usage, "streaming entry should be cleared once the step's final usage is persisted")
}

// TestQueryUsage_WindowsByStepStartTime verifies the secondary bug: a step
// that started before the query window but happened to finish inside it must
// no longer be counted (its work mostly predates the window), while a step
// that started inside the window is counted even though it hasn't completed
// yet. Windowing by started_at — not completed_at — is what makes both true.
func TestQueryUsage_WindowsByStepStartTime(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	now := time.Now()

	run := domain.NewRun("r-window", "develop")
	run.ProjectDir = "/proj"
	require.NoError(t, store.CreateRun(ctx, run))

	// Started well before the window, but completed just inside it.
	require.NoError(t, store.SaveCapture(ctx, "r-window", &domain.StepExecution{
		StepName:    "long-step",
		Result:      "success",
		StartedAt:   now.Add(-90 * time.Minute),
		CompletedAt: now.Add(-10 * time.Minute),
		Usage:       &domain.TokenUsage{InputTokens: 9000, OutputTokens: 1000, AgentName: "claude"},
	}))

	summaries, err := store.QueryUsage(ctx, ports.UsageQuery{
		ProjectDir: "/proj",
		Since:      now.Add(-time.Hour),
		Until:      now,
	})
	require.NoError(t, err)
	assert.Empty(t, summaries, "a step that started outside the window shouldn't be attributed to it just because it finished inside")
}

func TestListRunsFiltered_NoFilters(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	for _, id := range []string{"r1", "r2", "r3"} {
		r := domain.NewRun(id, "develop")
		r.StartedAt = time.Now()
		require.NoError(t, store.CreateRun(ctx, r))
	}

	// Empty filter returns all runs
	runs, err := store.ListRunsFiltered(ctx, domain.RunListFilter{})
	require.NoError(t, err)
	assert.Len(t, runs, 3)
}

func TestRunStore_ParentStepName_RoundTrip(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()

	run := domain.NewRun("child-run-1", "develop")
	run.ParentRunID = "parent-run-1"
	run.ParentStepName = "workflow_name"
	run.Start()

	require.NoError(t, store.CreateRun(ctx, run))

	got, err := store.GetRun(ctx, "child-run-1")
	require.NoError(t, err)
	assert.Equal(t, "workflow_name", got.ParentStepName)
	assert.Equal(t, "parent-run-1", got.ParentRunID)

	// Update and verify persisted
	got.ParentStepName = "updated_step"
	require.NoError(t, store.UpdateRun(ctx, got))

	got2, err := store.GetRun(ctx, "child-run-1")
	require.NoError(t, err)
	assert.Equal(t, "updated_step", got2.ParentStepName)
}

func TestRunStore_ParentStepName_NullForLegacyRows(t *testing.T) {
	// Simulate a database that predates the parent_step_name column by creating
	// a file-based DB, inserting a row without parent_step_name, then opening
	// it via NewStore (which runs the migration) and verifying NULL → "".
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy.db")

	// Bootstrap the old schema manually (no parent_step_name column).
	legacyDB, err := sql.Open("sqlite", dbPath)
	require.NoError(t, err)
	_, err = legacyDB.Exec(`
		CREATE TABLE IF NOT EXISTS runs (
			id TEXT PRIMARY KEY,
			workflow_name TEXT NOT NULL,
			state TEXT NOT NULL,
			active_steps TEXT,
			started_at TEXT,
			completed_at TEXT,
			project_dir TEXT NOT NULL DEFAULT '',
			error_message TEXT,
			container_id TEXT,
			base_sha TEXT,
			container_kept INTEGER NOT NULL DEFAULT 0,
			title TEXT NOT NULL DEFAULT '',
			is_host INTEGER NOT NULL DEFAULT 0,
			parent_run_id TEXT NOT NULL DEFAULT '',
			task_id TEXT NOT NULL DEFAULT '',
			task_title TEXT NOT NULL DEFAULT '',
			attempt_id TEXT NOT NULL DEFAULT ''
		);
	`)
	require.NoError(t, err)
	_, err = legacyDB.Exec(
		`INSERT INTO runs (id, workflow_name, state, active_steps, started_at, completed_at, project_dir) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"legacy-run-1", "develop", "pending", "", "", "", "/proj",
	)
	require.NoError(t, err)
	require.NoError(t, legacyDB.Close())

	// Open via NewStore — this runs the migration, adding parent_step_name TEXT.
	store, err := sqlite.NewStore(dbPath)
	require.NoError(t, err)
	defer store.Close()

	got, err := store.GetRun(context.Background(), "legacy-run-1")
	require.NoError(t, err)
	assert.Equal(t, "", got.ParentStepName, "legacy row should yield empty ParentStepName")
}

// TestRunStore_ParkedStateSurvivesRestart verifies that a run parked by the
// help-channel mechanism (state + thread info) is durable across a daemon
// restart: reopening the same on-disk database yields the same parked run.
func TestRunStore_ParkedStateSurvivesRestart(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "parked.db")

	store, err := sqlite.NewStore(dbPath)
	require.NoError(t, err)

	ctx := context.Background()
	run := domain.NewRun("run-1", "develop")
	run.TaskID = "task-a"
	run.AttemptID = "att-1"
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	run.State = domain.RunStateParked
	run.ParkedThreadID = "thread-1"
	run.ParkedTitle = "Which schema should I use?"
	require.NoError(t, store.UpdateRun(ctx, run))
	require.NoError(t, store.Close())

	// Simulate a daemon restart: reopen the same database file.
	restarted, err := sqlite.NewStore(dbPath)
	require.NoError(t, err)
	defer restarted.Close()

	got, err := restarted.GetRun(ctx, "run-1")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateParked, got.State)
	assert.Equal(t, "thread-1", got.ParkedThreadID)
	assert.Equal(t, "Which schema should I use?", got.ParkedTitle)
}

// TestStore_MigratesHumanStepPollsTable verifies that a database created
// before the poll-step rename (table human_step_polls) is renamed in place
// with its rows preserved, so in-flight waiting runs keep their poll state.
func TestStore_MigratesHumanStepPollsTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")

	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE human_step_polls (
		run_id      TEXT NOT NULL,
		step_name   TEXT NOT NULL,
		started_at  TEXT NOT NULL,
		last_poll_at TEXT NOT NULL,
		poll_count  INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (run_id, step_name)
	)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO human_step_polls VALUES ('r1', 'review', '2026-08-16T00:00:00Z', '2026-08-16T00:05:00Z', 3)`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	store, err := sqlite.NewStore(path)
	require.NoError(t, err)
	defer store.Close()

	rec, err := store.GetPoll(context.Background(), "r1", "review")
	require.NoError(t, err)
	require.NotNil(t, rec)
	assert.Equal(t, 3, rec.PollCount)
	assert.Equal(t, "review", rec.StepName)
}

func TestSaveAttempt_CollidingIDDoesNotStealAttemptFromAnotherTask(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	for _, id := range []string{"task-a", "task-b"} {
		require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: id, ProjectDir: "/p", CreatedAt: time.Now()}))
	}
	original := &domain.Attempt{ID: "same", TaskID: "task-a", StartedAt: time.Now(), Result: domain.AttemptResultSucceeded}
	require.NoError(t, store.SaveAttempt(ctx, original))

	colliding := &domain.Attempt{ID: "same", TaskID: "task-b", StartedAt: time.Now(), Result: domain.AttemptResultRunning}
	require.Error(t, store.SaveAttempt(ctx, colliding))

	got, err := store.GetAttempt(ctx, "same")
	require.NoError(t, err)
	assert.Equal(t, "task-a", got.TaskID)
	assert.Equal(t, domain.AttemptResultSucceeded, got.Result)
}

func TestSaveAttempt_UpdatesExistingAttemptOnSameTask(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: "task-a", ProjectDir: "/p", CreatedAt: time.Now()}))
	attempt := domain.NewAttempt("task-a")
	require.NoError(t, store.SaveAttempt(ctx, attempt))

	attempt.Complete(domain.AttemptResultFailed)
	require.NoError(t, store.SaveAttempt(ctx, attempt))

	got, err := store.GetAttempt(ctx, attempt.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AttemptResultFailed, got.Result)
	assert.False(t, got.EndedAt.IsZero())
}

func TestSaveAttempt_MissingTaskRowStillSaves(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	attempt := domain.NewAttempt("no-such-task")
	require.NoError(t, store.SaveAttempt(ctx, attempt))

	got, err := store.GetAttempt(ctx, attempt.ID)
	require.NoError(t, err)
	assert.Equal(t, "no-such-task", got.TaskID)
}

func TestNextAttemptID_IssuesDistinctIDsConcurrently(t *testing.T) {
	store, err := sqlite.NewStore(filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	const n = 200
	ids := make(chan string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := store.NextAttemptID(ctx)
			assert.NoError(t, err)
			ids <- id
		}()
	}
	wg.Wait()
	close(ids)

	seen := map[string]bool{}
	for id := range ids {
		assert.Len(t, id, 4)
		assert.False(t, seen[id], "reissued %s", id)
		seen[id] = true
	}
	assert.Len(t, seen, n)
}

func TestNextAttemptID_CounterSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	ctx := context.Background()

	store, err := sqlite.NewStore(path)
	require.NoError(t, err)
	first, err := store.NextAttemptID(ctx)
	require.NoError(t, err)
	require.NoError(t, store.Close())

	store, err = sqlite.NewStore(path)
	require.NoError(t, err)
	defer store.Close()
	second, err := store.NextAttemptID(ctx)
	require.NoError(t, err)

	assert.Equal(t, domain.AttemptIDFromSequence(1), first)
	assert.Equal(t, domain.AttemptIDFromSequence(2), second)
}

func TestNextAttemptID_SkipsIDsAlreadyOnAttemptsOrRuns(t *testing.T) {
	store, err := sqlite.NewStore(filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	// Legacy randomly generated IDs that happen to sit on the counter's path.
	require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: "t", ProjectDir: "/p", CreatedAt: time.Now()}))
	require.NoError(t, store.SaveAttempt(ctx, &domain.Attempt{
		ID: domain.AttemptIDFromSequence(1), TaskID: "t", StartedAt: time.Now(), Result: domain.AttemptResultFailed,
	}))
	run := domain.NewRun("legacy-run", "develop")
	run.ProjectDir = "/p"
	run.AttemptID = domain.AttemptIDFromSequence(2) // run whose attempt row is gone
	require.NoError(t, store.CreateRun(ctx, run))

	id, err := store.NextAttemptID(ctx)
	require.NoError(t, err)
	assert.Equal(t, domain.AttemptIDFromSequence(3), id)
}

func TestNextAttemptID_ErrorsWhenSpaceExhausted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	store, err := sqlite.NewStore(path)
	require.NoError(t, err)
	defer store.Close()

	raw, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer raw.Close()
	_, err = raw.Exec(`UPDATE attempt_id_sequence SET next_seq = ?`, domain.AttemptIDSpace)
	require.NoError(t, err)

	_, err = store.NextAttemptID(context.Background())
	assert.ErrorContains(t, err, "exhausted")
}

func TestSaveAttempt_ReposRoundTripAndAreFixedAfterInsert(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: "t", ProjectDir: "/p", CreatedAt: time.Now()}))
	attempt := domain.NewAttempt("t")
	attempt.Repos = []string{"pickup", "anarkana"}
	require.NoError(t, store.SaveAttempt(ctx, attempt))

	got, err := store.GetAttempt(ctx, attempt.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"pickup", "anarkana"}, got.Repos)

	// Completing from a copy that didn't load Repos must not clear them.
	partial := *attempt
	partial.Repos = nil
	partial.Complete(domain.AttemptResultSucceeded)
	require.NoError(t, store.SaveAttempt(ctx, &partial))

	got, err = store.GetAttempt(ctx, attempt.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AttemptResultSucceeded, got.Result)
	assert.Equal(t, []string{"pickup", "anarkana"}, got.Repos)
}

func TestSaveAttempt_PathSetRoundTripsAndIsFixedAfterInsert(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: "t", ProjectDir: "/p", CreatedAt: time.Now()}))
	attempt := domain.NewAttempt("t")
	attempt.Repos = []string{"billing"}
	attempt.PathSet = map[string][]string{"mono": {"services/billing", "go.mod"}}
	require.NoError(t, store.SaveAttempt(ctx, attempt))

	partial := *attempt
	partial.PathSet = nil
	partial.Complete(domain.AttemptResultSucceeded)
	require.NoError(t, store.SaveAttempt(ctx, &partial))

	got, err := store.GetAttempt(ctx, attempt.ID)
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"mono": {"services/billing", "go.mod"}}, got.PathSet)

	plain := domain.NewAttempt("t")
	require.NoError(t, store.SaveAttempt(ctx, plain))
	got, err = store.GetAttempt(ctx, plain.ID)
	require.NoError(t, err)
	assert.Nil(t, got.PathSet)
}

func TestSaveAttempt_NoReposReadsBackEmpty(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	attempt := domain.NewAttempt("t")
	require.NoError(t, store.SaveAttempt(ctx, attempt))

	got, err := store.GetAttempt(ctx, attempt.ID)
	require.NoError(t, err)
	assert.Empty(t, got.Repos)
}

func TestTaskBaseBranchRoundTrip(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: "t1", ProjectDir: "/p", BaseBranch: "release/1.x"}))

	got, err := store.GetTask(ctx, "t1")
	require.NoError(t, err)
	assert.Equal(t, "release/1.x", got.BaseBranch)
	for _, dir := range []string{"", "/p"} {
		all, err := store.ListTasks(ctx, dir)
		require.NoError(t, err)
		require.Len(t, all, 1)
		assert.Equal(t, "release/1.x", all[0].BaseBranch)
	}
	byID, err := store.ListTasksByIDs(ctx, []string{"t1"})
	require.NoError(t, err)
	require.Len(t, byID, 1)
	assert.Equal(t, "release/1.x", byID[0].BaseBranch)
}

// BaseBranch is fixed at insert: completing the attempt re-saves it from a
// value that may not carry the branch.
func TestStore_AttemptBaseBranchSurvivesResave(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	attempt := &domain.Attempt{ID: "at01", TaskID: "t1", StartedAt: time.Now(), BaseBranch: "feature/a"}
	require.NoError(t, store.SaveAttempt(ctx, attempt))

	attempt.BaseBranch = ""
	require.NoError(t, store.SaveAttempt(ctx, attempt))

	got, err := store.GetAttempt(ctx, "at01")
	require.NoError(t, err)
	assert.Equal(t, "feature/a", got.BaseBranch)
}

// A run an older version parked on a help thread cannot be resumed once the
// help channel is gone: the upgrade sweep fails it with a message that points
// at ask steps. Budget-parked and quiesced runs, and the stored thread rows,
// are left alone.
func TestStore_FailThreadParkedRuns(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "cloche.db")
	store, err := sqlite.NewStore(dbPath)
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	threadRun := domain.NewRun("thread-1", "develop")
	threadRun.State = domain.RunStateParked
	threadRun.ParkedThreadID = "thread-abc"
	threadRun.ParkedTitle = "Which schema?"
	threadRun.ProjectDir = "/work/alpha"
	threadRun.TaskID = "alpha-1"
	require.NoError(t, store.CreateRun(ctx, threadRun))

	budgetRun := domain.NewRun("budget-1", "develop")
	budgetRun.State = domain.RunStateParked
	budgetRun.ParkedTitle = "budget"
	require.NoError(t, store.CreateRun(ctx, budgetRun))

	quiesced := domain.NewRun("quiesced-1", "develop")
	quiesced.State = domain.RunStateParked
	require.NoError(t, store.CreateRun(ctx, quiesced))

	// Fixture: a stored thread row, as an older version left it.
	db, err := sql.Open("sqlite", dbPath)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.ExecContext(ctx, `INSERT INTO help_threads (id, channel, name, run_id, title, state, created_at, updated_at)
		VALUES ('thread-abc', 'alpha', 'ask-1', 'thread-1', 'Which schema?', 'awaiting_user', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`)
	require.NoError(t, err)

	failed, err := store.FailThreadParkedRuns(ctx)
	require.NoError(t, err)
	require.Len(t, failed, 1)
	assert.Equal(t, "thread-1", failed[0].ID)
	assert.Equal(t, "alpha-1", failed[0].TaskID)

	got, err := store.GetRun(ctx, "thread-1")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateFailed, got.State)
	assert.Contains(t, got.ErrorMessage, "ask step")
	assert.False(t, got.CompletedAt.IsZero())

	for _, id := range []string{"budget-1", "quiesced-1"} {
		r, err := store.GetRun(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, domain.RunStateParked, r.State, id)
	}

	// The thread row is untouched.
	var state, updated string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT state, updated_at FROM help_threads WHERE id = 'thread-abc'`).Scan(&state, &updated))
	assert.Equal(t, "awaiting_user", state)
	assert.Equal(t, "2026-01-01T00:00:00Z", updated)

	// A second sweep finds nothing.
	again, err := store.FailThreadParkedRuns(ctx)
	require.NoError(t, err)
	assert.Empty(t, again)
}

func TestListRepositories_SeedsTheProjectRootOnFirstAccess(t *testing.T) {
	store, err := sqlite.NewStore(filepath.Join(t.TempDir(), "cloche.db"))
	require.NoError(t, err)
	defer store.Close()
	root := t.TempDir()

	repos, err := store.ListRepositories(context.Background(), root)
	require.NoError(t, err)

	require.Len(t, repos, 1)
	assert.Equal(t, root, repos[0].Path)
}

func TestClearContainerKept_ChangesOnlyTheFlagOfTheNamedRun(t *testing.T) {
	store, err := sqlite.NewStore(filepath.Join(t.TempDir(), "cloche.db"))
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	start := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second)
	end := start.Add(time.Hour)
	for _, attempt := range []string{"a1", "a2"} {
		r := domain.NewRun("r1", "develop")
		r.ProjectDir, r.ContainerID, r.AttemptID = "/work/p", "cl-"+attempt, attempt
		r.State, r.ContainerKept = domain.RunStateFailed, true
		r.Title, r.StartedAt, r.CompletedAt = "Fix the thing", start, end
		require.NoError(t, store.CreateRun(ctx, r))
	}

	require.NoError(t, store.ClearContainerKept(ctx, "a1", "r1"))

	got, err := store.GetRunByAttempt(ctx, "a1", "r1")
	require.NoError(t, err)
	assert.False(t, got.ContainerKept)
	assert.Equal(t, "Fix the thing", got.Title)
	assert.True(t, got.StartedAt.Equal(start), "start %v", got.StartedAt)
	assert.True(t, got.CompletedAt.Equal(end), "end %v", got.CompletedAt)
	assert.Equal(t, domain.RunStateFailed, got.State)

	other, err := store.GetRunByAttempt(ctx, "a2", "r1")
	require.NoError(t, err)
	assert.True(t, other.ContainerKept, "the run of another attempt keeps its flag")
}

// A task database from before tasks had a base branch opens without manual
// steps; its tasks are based on main.
func TestNewStore_MigratesTaskDatabaseWithoutBaseBranch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cloche.db")
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE tasks (
		id TEXT PRIMARY KEY,
		title TEXT NOT NULL DEFAULT '',
		source TEXT NOT NULL DEFAULT 'external',
		project_dir TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT ''
	)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO tasks (id, title) VALUES ('t1', 'Old work')`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	store, err := sqlite.NewStore(path)
	require.NoError(t, err)
	defer store.Close()

	got, err := store.GetTask(context.Background(), "t1")
	require.NoError(t, err)
	assert.Equal(t, "Old work", got.Title)
	assert.Equal(t, "main", got.EffectiveBaseBranch())
}

func TestStore_TakeShutdownCancelledRuns(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	shut := domain.NewRun("shut-1", "develop")
	shut.Start()
	shut.ProjectDir, shut.TaskID, shut.UserInitiated = "/work/alpha", "alpha-1", false
	shut.CancelForShutdown()
	require.NoError(t, store.CreateRun(ctx, shut))

	stopped := domain.NewRun("stopped-1", "develop")
	stopped.Start()
	stopped.Complete(domain.RunStateCancelled)
	require.NoError(t, store.CreateRun(ctx, stopped))

	ok := domain.NewRun("ok-1", "develop")
	ok.Start()
	ok.Complete(domain.RunStateSucceeded)
	require.NoError(t, store.CreateRun(ctx, ok))

	parked := domain.NewRun("parked-1", "develop")
	parked.State = domain.RunStateParked
	require.NoError(t, store.CreateRun(ctx, parked))

	got, err := store.TakeShutdownCancelledRuns(ctx)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "shut-1", got[0].ID)
	assert.Equal(t, "/work/alpha", got[0].ProjectDir)
	assert.Equal(t, "alpha-1", got[0].TaskID)
	assert.False(t, got[0].UserInitiated)

	again, err := store.TakeShutdownCancelledRuns(ctx)
	require.NoError(t, err)
	require.Len(t, again, 1, "selecting does not clear the marker")
	assert.Equal(t, "shut-1", again[0].ID)
	assert.Equal(t, domain.ShutdownCancelMessage, again[0].ErrorMessage)
}

func TestStore_ClearShutdownMarker(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	for _, id := range []string{"shut-1", "shut-2"} {
		r := domain.NewRun(id, "develop")
		r.Start()
		r.ProjectDir, r.TaskID = "/work/alpha", "alpha-"+id
		r.CancelForShutdown()
		require.NoError(t, store.CreateRun(ctx, r))
	}
	stopped := domain.NewRun("stopped-1", "develop")
	stopped.Start()
	stopped.Complete(domain.RunStateCancelled)
	require.NoError(t, store.CreateRun(ctx, stopped))

	require.NoError(t, store.ClearShutdownMarker(ctx, nil))
	require.NoError(t, store.ClearShutdownMarker(ctx, []string{"stopped-1", "unknown"}))
	got, err := store.TakeShutdownCancelledRuns(ctx)
	require.NoError(t, err)
	assert.Len(t, got, 2)

	require.NoError(t, store.ClearShutdownMarker(ctx, []string{"shut-1"}))
	got, err = store.TakeShutdownCancelledRuns(ctx)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "shut-2", got[0].ID)

	r, err := store.GetRun(ctx, "shut-1")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateCancelled, r.State)
	assert.Equal(t, "alpha-shut-1", r.TaskID)
	assert.Empty(t, r.ErrorMessage)
}

func TestListActiveRunsByProject(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	mk := func(id, dir string, st domain.RunState) {
		r := domain.NewRun(id, "develop")
		r.ProjectDir = dir
		r.StartedAt = time.Now()
		r.State = st
		require.NoError(t, store.CreateRun(ctx, r))
	}
	for i := 0; i < 50; i++ {
		mk(fmt.Sprintf("done-%d", i), "/p/a", domain.RunStateSucceeded)
	}
	mk("failed", "/p/a", domain.RunStateFailed)
	mk("parked", "/p/a", domain.RunStateParked)
	mk("pending", "/p/a", domain.RunStatePending)
	mk("running", "/p/a", domain.RunStateRunning)
	mk("waiting", "/p/a", domain.RunStateWaiting)
	mk("other-running", "/p/b", domain.RunStateRunning)

	runs, err := store.ListActiveRunsByProject(ctx, "/p/a")
	require.NoError(t, err)
	var ids []string
	for _, r := range runs {
		assert.True(t, domain.IsActiveRunState(r.State))
		ids = append(ids, r.ID)
	}
	assert.ElementsMatch(t, []string{"pending", "running", "waiting"}, ids)
}

func TestStore_HasActiveRunForTask(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	mk := func(id, project, task string, state domain.RunState) {
		r := domain.NewRun(id, "develop")
		r.ProjectDir, r.TaskID, r.State = project, task, state
		require.NoError(t, store.CreateRun(ctx, r))
	}
	for i, st := range []domain.RunState{domain.RunStatePending, domain.RunStateRunning, domain.RunStateWaiting, domain.RunStateParked} {
		task := fmt.Sprintf("live-%d", i)
		mk("done-"+task, "/work/alpha", task, domain.RunStateFailed)
		mk("live-"+task, "/work/alpha", task, st)
		got, err := store.HasActiveRunForTask(ctx, "/work/alpha", task, []string{"done-" + task})
		require.NoError(t, err)
		assert.True(t, got, string(st))
		got, err = store.HasActiveRunForTask(ctx, "/work/alpha", task, []string{"done-" + task, "live-" + task})
		require.NoError(t, err)
		assert.False(t, got, "excluded by id: "+string(st))
	}
	for i, st := range []domain.RunState{domain.RunStateSucceeded, domain.RunStateFailed, domain.RunStateCancelled} {
		task := fmt.Sprintf("dead-%d", i)
		mk("dead-"+task, "/work/alpha", task, st)
		got, err := store.HasActiveRunForTask(ctx, "/work/alpha", task, nil)
		require.NoError(t, err)
		assert.False(t, got, string(st))
	}
	mk("other-1", "/work/beta", "beta-1", domain.RunStateRunning)
	got, err := store.HasActiveRunForTask(ctx, "/work/alpha", "beta-1", nil)
	require.NoError(t, err)
	assert.False(t, got, "same task id under another project does not count")
}
