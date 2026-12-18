package grpc

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
)

// directRunFixture is a git project with a container workflow "develop": one
// container step, then a call to a host workflow that waits for a file.
type directRunFixture struct {
	dir   string
	store *sqlite.Store
	rt    *fakeAgentRuntime
	srv   *ClocheServer

	mu        sync.Mutex
	extracted []docker.ExtractOptions
}

func newDirectRunFixture(t *testing.T) *directRunFixture {
	t.Helper()
	f := &directRunFixture{dir: t.TempDir(), rt: newFakeAgentRuntime()}
	initGitRepo(t, f.dir)
	require.NoError(t, os.MkdirAll(filepath.Join(f.dir, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, ".cloche", "develop.cloche"), []byte(`workflow develop {
  step build {
    run     = "true"
    results = [success, fail]
  }
  step consult {
    workflow_name = "answer"
    timeout       = "1m"
    results       = [success, fail]
  }
  build:success   -> consult
  build:fail      -> abort
  consult:success -> done
  consult:fail    -> abort
}
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, ".cloche", "answer.cloche"), []byte(`workflow answer {
  host { }
  step wait {
    poll     = "test -f $CLOCHE_PROJECT_DIR/answered && echo CLOCHE_RESULT:success; true"
    interval = "1s"
    results  = [success, fail]
  }
  wait:success -> done
  wait:fail    -> abort
}
`), 0o644))

	var err error
	f.store, err = sqlite.NewStore(":memory:")
	require.NoError(t, err)
	f.srv = NewClocheServerWithCaptures(f.store, f.store, f.rt, "img")
	f.srv.SetTaskStore(f.store)
	f.srv.SetContainerPool(f.rt.pool)
	f.srv.extractResultsFn = func(_ context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.extracted = append(f.extracted, opts)
		return docker.ExtractResult{}, nil
	}
	t.Cleanup(func() {
		f.srv.BeginShutdown()
		assert.Empty(t, f.srv.WaitHostRuns(10*time.Second))
		f.store.Close()
	})
	return f
}

func (f *directRunFixture) start(t *testing.T) *pb.RunWorkflowResponse {
	t.Helper()
	resp, err := f.srv.RunWorkflow(context.Background(), &pb.RunWorkflowRequest{ProjectDir: f.dir, WorkflowName: "develop"})
	require.NoError(t, err)
	return resp
}

func (f *directRunFixture) await(t *testing.T, runID string, want domain.RunState) *domain.Run {
	t.Helper()
	var run *domain.Run
	require.Eventually(t, func() bool {
		var err error
		run, err = f.store.GetRun(context.Background(), runID)
		return err == nil && run.State == want
	}, 15*time.Second, 20*time.Millisecond, "run never became %s", want)
	return run
}

func (f *directRunFixture) running() int {
	f.rt.mu.Lock()
	defer f.rt.mu.Unlock()
	return len(f.rt.stops)
}

func TestDirectRun_PublishesResultBranchAndRemovesContainer(t *testing.T) {
	f := newDirectRunFixture(t)
	f.rt.script("", "success")
	resp := f.start(t)

	waiting := f.await(t, resp.RunId, domain.RunStateWaiting)
	assert.False(t, waiting.IsHost)
	assert.Equal(t, 1, f.running())
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "answered"), nil, 0o644))

	run := f.await(t, resp.RunId, domain.RunStateSucceeded)
	require.Eventually(t, func() bool { return f.running() == 0 }, 5*time.Second, 20*time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.extracted, 1)
	assert.Equal(t, "cloche/"+resp.RunId, f.extracted[0].Branch)
	assert.Equal(t, gitHEAD(f.dir), f.extracted[0].BaseSHA)
	assert.Equal(t, gitHEAD(f.dir), run.BaseSHA)
	require.Eventually(t, func() bool {
		attempt, err := f.store.GetAttempt(context.Background(), resp.AttemptId)
		return err == nil && attempt.Result == domain.AttemptResultSucceeded
	}, 5*time.Second, 20*time.Millisecond)
}

func TestDirectRun_FailedRunKeepsContainer(t *testing.T) {
	f := newDirectRunFixture(t)
	f.rt.script("", "fail")
	resp := f.start(t)

	f.await(t, resp.RunId, domain.RunStateFailed)
	require.Eventually(t, func() bool {
		run, err := f.store.GetRun(context.Background(), resp.RunId)
		return err == nil && run.ContainerKept
	}, 5*time.Second, 20*time.Millisecond)
}

func TestDirectRun_StopWhileWaiting(t *testing.T) {
	f := newDirectRunFixture(t)
	f.rt.script("", "success")
	resp := f.start(t)
	f.await(t, resp.RunId, domain.RunStateWaiting)

	_, err := f.srv.StopRun(context.Background(), &pb.StopRunRequest{TaskId: resp.TaskId})
	require.NoError(t, err)
	assert.Empty(t, f.srv.WaitHostRuns(10*time.Second))
	f.await(t, resp.RunId, domain.RunStateCancelled)
	assert.Equal(t, 0, f.running())
}

// A resumed container run calls its host workflow on the host too.
func TestDirectRun_ResumeCallsHostWorkflow(t *testing.T) {
	f := newDirectRunFixture(t)
	f.rt.script("", "success")
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "answered"), nil, 0o644))
	ctx := context.Background()

	failed := domain.NewRun("old-develop", "develop")
	failed.ProjectDir, failed.TaskID, failed.AttemptID = f.dir, "user-old", "old"
	failed.State = domain.RunStateFailed
	require.NoError(t, f.store.CreateRun(ctx, failed))
	require.NoError(t, f.store.SaveCapture(ctx, failed.ID, &domain.StepExecution{StepName: "build", Result: "success", CompletedAt: time.Now()}))
	require.NoError(t, f.store.SaveCapture(ctx, failed.ID, &domain.StepExecution{StepName: "consult", Result: "fail", CompletedAt: time.Now()}))

	resp, err := f.srv.resumeRun(ctx, failed.ID, "consult", resumeRebuild)
	require.NoError(t, err)
	f.await(t, resp.RunId, domain.RunStateSucceeded)
}

// Resuming a run whose task is closed in the tracker fails, naming the task,
// and starts nothing; an open task still resumes.
func TestResume_ClosedTaskFailsCleanly(t *testing.T) {
	f := newDirectRunFixture(t)
	ctx := context.Background()
	failed := domain.NewRun("old-closed", "develop")
	failed.ProjectDir, failed.TaskID, failed.AttemptID = f.dir, "TASK-CLOSED", "old-closed"
	failed.State = domain.RunStateFailed
	require.NoError(t, f.store.CreateRun(ctx, failed))
	require.NoError(t, f.store.SaveCapture(ctx, failed.ID, &domain.StepExecution{StepName: "consult", Result: "fail", CompletedAt: time.Now()}))

	f.srv.SetTaskStatusLookup(statusStub{host.TrackerClosed})
	_, err := f.srv.resumeRun(ctx, failed.ID, "consult", resumeRebuild)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "TASK-CLOSED")
	assert.Contains(t, err.Error(), "closed")
	assert.ErrorIs(t, err, host.ErrTaskClosed)
	runs, _ := f.store.ListRunsFiltered(ctx, domain.RunListFilter{TaskID: "TASK-CLOSED"})
	assert.Len(t, runs, 1, "no new run was created")
}

type statusStub struct{ s host.TrackerStatus }

func (s statusStub) TaskStatus(context.Context, string, string) (host.TrackerStatus, error) {
	return s.s, nil
}
