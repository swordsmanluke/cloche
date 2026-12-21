package grpc_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/budget"
	"github.com/swordsmanluke/cloche/internal/domain"
)

type budgetReader struct {
	pct float64
	err error
}

func (b *budgetReader) Read(context.Context) (budget.Reading, error) {
	return budget.Reading{WeeklyPercent: b.pct}, b.err
}

// overCapMonitor returns a monitor already over a 5% cap.
func overCapMonitor(t *testing.T, grace time.Duration) (*budget.Monitor, *budgetReader) {
	t.Helper()
	r := &budgetReader{pct: 10}
	m := budget.NewMonitor(budget.Config{UsagePercentPerDay: 5, Grace: grace}, r, "")
	m.Check(context.Background()) // baseline
	r.pct = 20
	require.True(t, m.Check(context.Background()).Over)
	return m, r
}

func TestGetBudget_StatusWarningAndNeedsYou(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	srv := server.NewClocheServerWithCaptures(store, store, nil, "")

	// No budget configured: disabled, no attention item.
	resp, err := srv.GetBudget(ctx, &pb.GetBudgetRequest{})
	require.NoError(t, err)
	assert.False(t, resp.Enabled)

	m, r := overCapMonitor(t, time.Hour)
	srv.SetBudget(m)

	resp, err = srv.GetBudget(ctx, &pb.GetBudgetRequest{})
	require.NoError(t, err)
	assert.True(t, resp.Enabled)
	assert.True(t, resp.Over)
	assert.Equal(t, 5.0, resp.CapPercent)
	assert.Equal(t, 10.0, resp.UsedPercent)
	assert.NotEmpty(t, resp.ClearsAt)
	assert.NotEmpty(t, resp.GraceEndsAt)
	assert.Contains(t, resp.Description, "OVER CAP")

	att, err := srv.GetAttention(ctx, &pb.GetAttentionRequest{All: true})
	require.NoError(t, err)
	require.Len(t, att.Items, 1)
	assert.Equal(t, "budget", att.Items[0].Kind)
	assert.Contains(t, att.Items[0].Reason, "5% daily cap")
	assert.Contains(t, att.Items[0].Reason, "clears")

	// Usage back under the cap: the item goes away on its own.
	r.pct = 11
	m.Check(ctx)
	att, err = srv.GetAttention(ctx, &pb.GetAttentionRequest{All: true})
	require.NoError(t, err)
	assert.Empty(t, att.Items)
}

// A hand-started run is not blocked by the cap; it carries a warning instead.
func TestRunWorkflow_OverCapWarnsButResumeFlowStillWorks(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	srv := server.NewClocheServerWithCaptures(store, store, nil, "")
	m, _ := overCapMonitor(t, time.Hour)
	srv.SetBudget(m)

	// Reaching the budget warning on a successful start needs a real
	// workflow; the resume path below exercises the same wrapper.
	ctx := context.Background()
	hostRun := budgetParkedRun(t, ctx, store, srv)
	md := metadata.Pairs("x-cloche-resume-run-id", hostRun.ID)
	resp, err := srv.RunWorkflow(metadata.NewIncomingContext(ctx, md), &pb.RunWorkflowRequest{})
	require.NoError(t, err)
	assert.Contains(t, resp.BudgetWarning, "daily budget cap")
	assert.Contains(t, resp.BudgetWarning, "by hand")
}

func budgetParkedRun(t *testing.T, ctx context.Context, store *sqlite.Store, srv *server.ClocheServer) *domain.Run {
	t.Helper()
	taskID, attemptID := "user-bb22", "bb22"
	require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: taskID, Title: "t", ProjectDir: "/proj", CreatedAt: time.Now()}))
	require.NoError(t, store.SaveAttempt(ctx, &domain.Attempt{ID: attemptID, TaskID: taskID, StartedAt: time.Now().Add(-time.Minute), Result: domain.AttemptResultRunning}))

	run := domain.NewRun(domain.GenerateRunID("main", attemptID), "main")
	run.TaskID, run.AttemptID, run.IsHost, run.ProjectDir = taskID, attemptID, true, "/proj"
	run.State = domain.RunStateRunning
	run.StartedAt = time.Now().Add(-time.Minute)
	run.ActiveSteps = []string{"build"}
	require.NoError(t, store.CreateRun(ctx, run))
	require.NoError(t, store.UpdateRun(ctx, run))

	require.Equal(t, 1, srv.ParkRunsForBudget(ctx))
	got, err := store.GetRun(ctx, run.ID)
	require.NoError(t, err)
	return got
}

func TestParkRunsForBudget_ParksInFlightRunsAndRecordsStep(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	srv := server.NewClocheServerWithCaptures(store, store, nil, "")

	run := budgetParkedRun(t, ctx, store, srv)
	assert.Equal(t, domain.RunStateParked, run.State)

	// A run waiting on a poll step spends nothing and is left alone.
	waiting := domain.NewRun("waiting-run", "main")
	waiting.ProjectDir = "/proj"
	require.NoError(t, store.CreateRun(ctx, waiting))
	waiting.State = domain.RunStateWaiting
	require.NoError(t, store.UpdateRun(ctx, waiting))
	defer func() {
		got, _ := store.GetRun(ctx, "waiting-run")
		assert.Equal(t, domain.RunStateWaiting, got.State)
	}()

	// A finished run is left alone.
	done := domain.NewRun("done-run", "main")
	done.ProjectDir = "/proj"
	done.State = domain.RunStateSucceeded
	require.NoError(t, store.CreateRun(ctx, done))
	require.Equal(t, 0, srv.ParkRunsForBudget(ctx), "parked runs are no longer in flight")
	got, _ := store.GetRun(ctx, "done-run")
	assert.Equal(t, domain.RunStateSucceeded, got.State)

	step, ok, err := store.GetContextKey(ctx, run.TaskID, run.AttemptID, run.ID, "_budget.park_step")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "build", step)
}

// The grace timer parks in-flight runs; cloche resume then continues them.
func TestBudgetGrace_ParksThenResumeContinues(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	srv := server.NewClocheServerWithCaptures(store, store, nil, "")
	srv.SetTaskStore(store)

	taskID, attemptID := "user-cc33", "cc33"
	require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: taskID, Title: "t", ProjectDir: "/proj", CreatedAt: time.Now()}))
	require.NoError(t, store.SaveAttempt(ctx, &domain.Attempt{ID: attemptID, TaskID: taskID, StartedAt: time.Now().Add(-time.Minute), Result: domain.AttemptResultRunning}))
	run := domain.NewRun(domain.GenerateRunID("main", attemptID), "main")
	run.TaskID, run.AttemptID, run.IsHost, run.ProjectDir = taskID, attemptID, true, "/proj"
	run.State = domain.RunStateRunning
	run.StartedAt = time.Now().Add(-time.Minute)
	run.ActiveSteps = []string{"build"}
	require.NoError(t, store.CreateRun(ctx, run))
	require.NoError(t, store.UpdateRun(ctx, run))

	// Hit the cap with a short grace: the timer must park the run.
	r := &budgetReader{pct: 1}
	m := budget.NewMonitor(budget.Config{UsagePercentPerDay: 5, Grace: 50 * time.Millisecond}, r, "")
	srv.SetBudget(m)
	m.Check(ctx)

	got, _ := store.GetRun(ctx, run.ID)
	require.Equal(t, domain.RunStateRunning, got.State, "under the cap nothing is touched")

	r.pct = 9
	require.True(t, m.Check(ctx).Over)
	got, _ = store.GetRun(ctx, run.ID)
	assert.Equal(t, domain.RunStateRunning, got.State, "in flight runs get the grace period first")

	require.Eventually(t, func() bool {
		g, _ := store.GetRun(ctx, run.ID)
		return g.State == domain.RunStateParked
	}, 3*time.Second, 10*time.Millisecond, "the grace timer parks the run")

	// cloche resume: the parked run continues as a new attempt from the step
	// that was interrupted, and the parked run stops counting as resumable.
	md := metadata.Pairs("x-cloche-resume-run-id", run.ID)
	resp, err := srv.RunWorkflow(metadata.NewIncomingContext(ctx, md), &pb.RunWorkflowRequest{})
	require.NoError(t, err)
	assert.NotEmpty(t, resp.RunId)
	assert.NotEqual(t, attemptID, resp.AttemptId)
	old, _ := store.GetRun(ctx, run.ID)
	assert.Equal(t, domain.RunStateCancelled, old.State)
}

func TestResume_PlainParkedRunStillRejected(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	srv := server.NewClocheServerWithCaptures(store, store, nil, "")

	run := domain.NewRun("r-help", "main")
	run.ProjectDir = "/proj"
	run.State = domain.RunStateParked
	run.ParkedThreadID = "thread-1" // parked on a help thread, not the budget
	require.NoError(t, store.CreateRun(ctx, run))
	require.NoError(t, store.UpdateRun(ctx, run))

	md := metadata.Pairs("x-cloche-resume-run-id", run.ID)
	_, err = srv.RunWorkflow(metadata.NewIncomingContext(ctx, md), &pb.RunWorkflowRequest{})
	assert.Error(t, err)
}

// Usage that can't be read leaves the cap unenforced; "Needs you" must say so.
func TestBudgetAttention_ReadFailure(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	srv := server.NewClocheServerWithCaptures(store, store, nil, "")
	m := budget.NewMonitor(budget.Config{UsagePercentPerDay: 5}, &budgetReader{err: errors.New("claude: not found")}, "")
	srv.SetBudget(m)
	m.Check(ctx)

	att, err := srv.GetAttention(ctx, &pb.GetAttentionRequest{All: true})
	require.NoError(t, err)
	require.Len(t, att.Items, 1)
	assert.Equal(t, "budget", att.Items[0].Kind)
	assert.Contains(t, att.Items[0].Reason, "not enforced")
	assert.Contains(t, att.Items[0].Reason, "claude: not found")
}

// Runs parked by the cap stay in "Needs you" after the cap clears, by ID,
// until they are resumed.
func TestBudgetAttention_ParkedRunsOutliveTheCap(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	srv := server.NewClocheServerWithCaptures(store, store, nil, "")
	srv.SetTaskStore(store)
	m, r := overCapMonitor(t, time.Hour)
	srv.SetBudget(m)
	run := budgetParkedRun(t, ctx, store, srv)

	r.pct = 11
	require.False(t, m.Check(ctx).Over)
	att, err := srv.GetAttention(ctx, &pb.GetAttentionRequest{All: true})
	require.NoError(t, err)
	require.Len(t, att.Items, 1)
	assert.Contains(t, att.Items[0].Reason, run.ID)
	assert.Contains(t, att.Items[0].Reason, "cloche resume")
	assert.Empty(t, att.Items[0].Since)

	md := metadata.Pairs("x-cloche-resume-run-id", run.ID)
	_, err = srv.RunWorkflow(metadata.NewIncomingContext(ctx, md), &pb.RunWorkflowRequest{})
	require.NoError(t, err)
	att, err = srv.GetAttention(ctx, &pb.GetAttentionRequest{All: true})
	require.NoError(t, err)
	assert.Empty(t, att.Items)
}

// Parks a host run that is really executing a step, then resumes it: the run
// must end parked (not failed), and the resumed run must finish the work.
func TestBudgetPark_LiveHostRunParksAndResumes(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	srv := server.NewClocheServerWithCaptures(store, store, nil, "")
	srv.SetTaskStore(store)

	dir := t.TempDir()
	started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "host.cloche"), []byte(`workflow slow {
  host {}
  step work {
    run     = "touch `+started+`; test -f `+release+` || sleep 60"
    results = [success, fail]
  }
  work:success -> done
  work:fail    -> abort
}
`), 0644))

	resp, err := srv.RunWorkflow(ctx, &pb.RunWorkflowRequest{ProjectDir: dir, WorkflowName: "slow"})
	require.NoError(t, err)
	require.Eventually(t, func() bool { _, err := os.Stat(started); return err == nil }, 10*time.Second, 20*time.Millisecond)

	require.Equal(t, 1, srv.ParkRunsForBudget(ctx))
	// Give the cancelled step time to unwind; it must not turn the park into a failure.
	time.Sleep(500 * time.Millisecond)
	parked, err := store.GetRun(ctx, resp.RunId)
	require.NoError(t, err)
	require.Equal(t, domain.RunStateParked, parked.State)

	require.NoError(t, os.WriteFile(release, nil, 0644))
	md := metadata.Pairs("x-cloche-resume-run-id", resp.RunId)
	resumed, err := srv.RunWorkflow(metadata.NewIncomingContext(ctx, md), &pb.RunWorkflowRequest{})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		g, err := store.GetRun(ctx, resumed.RunId)
		return err == nil && g.State == domain.RunStateSucceeded
	}, 10*time.Second, 20*time.Millisecond, "the resumed run finishes the parked step")
}

// parkedHostRun stores a parked run for taskID; title is its ParkedTitle.
func parkedHostRun(t *testing.T, store *sqlite.Store, dir, taskID, attemptID, title string) *domain.Run {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: taskID, Title: "t", ProjectDir: dir, CreatedAt: time.Now()}))
	require.NoError(t, store.SaveAttempt(ctx, &domain.Attempt{ID: attemptID, TaskID: taskID, StartedAt: time.Now().Add(-time.Hour), Result: domain.AttemptResultRunning}))
	run := domain.NewRun(domain.GenerateRunID("main", attemptID), "main")
	run.TaskID, run.AttemptID, run.IsHost, run.ProjectDir = taskID, attemptID, true, dir
	run.State = domain.RunStateParked
	run.ParkedTitle = title
	require.NoError(t, store.CreateRun(ctx, run))
	require.NoError(t, store.UpdateRun(ctx, run))
	return run
}

// A new attempt of a task (not a resume) ends the task's budget-parked run;
// quiesce-parked runs and other tasks' budget-parked runs are left alone.
func TestNewAttempt_SupersedesBudgetParkedRunOfSameTask(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	srv := server.NewClocheServerWithCaptures(store, store, nil, "")
	srv.SetTaskStore(store)

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "host.cloche"), []byte(`workflow main {
  host {}
  step work {
    run     = "true"
    results = [success, fail]
  }
  work:success -> done
  work:fail    -> abort
}
`), 0644))

	budgetRun := parkedHostRun(t, store, dir, "task-a", "aa01", "budget")
	otherTask := parkedHostRun(t, store, dir, "task-b", "bb01", "budget")
	quiesced := parkedHostRun(t, store, dir, "task-c", "cc01", "quiesce")
	// Quiesce-parked run of a task that gets a new attempt below.
	sameTaskQuiesced := parkedHostRun(t, store, dir, "task-a2", "dd01", "quiesce")

	n, err := store.CountParkedRunsByProject(ctx, dir)
	require.NoError(t, err)
	require.EqualValues(t, 4, n)

	_, err = srv.RunWorkflow(ctx, &pb.RunWorkflowRequest{ProjectDir: dir, WorkflowName: "main", IssueId: "task-a"})
	require.NoError(t, err)
	_, err = srv.RunWorkflow(ctx, &pb.RunWorkflowRequest{ProjectDir: dir, WorkflowName: "main", IssueId: "task-a2"})
	require.NoError(t, err)

	got, _ := store.GetRun(ctx, budgetRun.ID)
	assert.Equal(t, domain.RunStateCancelled, got.State, "budget-parked run of the restarted task ends")
	got, _ = store.GetRun(ctx, otherTask.ID)
	assert.Equal(t, domain.RunStateParked, got.State, "another task's parked run stays")
	got, _ = store.GetRun(ctx, sameTaskQuiesced.ID)
	assert.Equal(t, domain.RunStateParked, got.State, "quiesce-parked runs are not touched")
	got, _ = store.GetRun(ctx, quiesced.ID)
	assert.Equal(t, domain.RunStateParked, got.State)

	n, err = store.CountParkedRunsByProject(ctx, dir)
	require.NoError(t, err)
	assert.EqualValues(t, 3, n)

	// The host runs started above are asynchronous; let them finish before the
	// store closes and the temp dir is removed.
	require.Eventually(t, func() bool {
		for _, task := range []string{"task-a", "task-a2"} {
			runs, err := store.ListRunsFiltered(ctx, domain.RunListFilter{ProjectDir: dir, TaskID: task})
			if err != nil {
				return false
			}
			for _, r := range runs {
				if r.State == domain.RunStateRunning || r.State == domain.RunStatePending {
					return false
				}
			}
		}
		return true
	}, 10*time.Second, 20*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
}
