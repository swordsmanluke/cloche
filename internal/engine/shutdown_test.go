package engine_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
)

// shutdownWorkflow is develop -> stage on success, develop -> unclaim on
// fail: the shape of the vertical run (plan-feature -> stage-feature, with
// unclaim on the fail branch) that kept starting steps after shutdown.
func shutdownWorkflow() *domain.Workflow {
	return &domain.Workflow{
		Name: "shutdown-test",
		Steps: map[string]*domain.Step{
			"develop": {Name: "develop", Type: domain.StepTypeScript, Results: []string{"success", "fail"}},
			"stage":   {Name: "stage", Type: domain.StepTypeScript, Results: []string{"success", "fail"}},
			"unclaim": {Name: "unclaim", Type: domain.StepTypeScript, Results: []string{"success", "fail"}},
		},
		Wiring: []domain.Wire{
			{From: "develop", Result: "success", To: "stage"},
			{From: "develop", Result: "fail", To: "unclaim"},
			{From: "stage", Result: "success", To: domain.StepDone},
			{From: "stage", Result: "fail", To: "unclaim"},
			{From: "unclaim", Result: "success", To: domain.StepAbort},
			{From: "unclaim", Result: "fail", To: domain.StepAbort},
		},
		EntryStep: "develop",
	}
}

// recordingExecutor records each step it starts. Steps named in block wait
// for their context (or, with ignoreCancel, for release) and then return
// result.
type recordingExecutor struct {
	mu           sync.Mutex
	started      []string
	startedCh    chan string
	block        map[string]bool
	ignoreCancel bool
	release      chan struct{}
	result       string
	stepErrs     map[string]error // ctx.Err() seen by each blocked step
}

func newRecordingExecutor(block ...string) *recordingExecutor {
	r := &recordingExecutor{
		startedCh: make(chan string, 16),
		block:     map[string]bool{},
		release:   make(chan struct{}),
		result:    "fail",
		stepErrs:  map[string]error{},
	}
	for _, b := range block {
		r.block[b] = true
	}
	return r
}

func (r *recordingExecutor) Execute(ctx context.Context, step *domain.Step) (domain.StepResult, error) {
	r.mu.Lock()
	r.started = append(r.started, step.Name)
	r.mu.Unlock()
	r.startedCh <- step.Name
	if !r.block[step.Name] {
		return domain.StepResult{Result: "success"}, nil
	}
	if r.ignoreCancel {
		<-r.release
	} else {
		<-ctx.Done()
	}
	r.mu.Lock()
	r.stepErrs[step.Name] = ctx.Err()
	r.mu.Unlock()
	return domain.StepResult{Result: r.result}, nil
}

func (r *recordingExecutor) startedSteps() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.started...)
}

func waitStarted(t *testing.T, r *recordingExecutor, step string) {
	t.Helper()
	select {
	case got := <-r.startedCh:
		require.Equal(t, step, got)
	case <-time.After(5 * time.Second):
		t.Fatalf("step %s did not start", step)
	}
}

type engineOutcome struct {
	run *domain.Run
	err error
}

func runAsync(ctx context.Context, exec engine.StepExecutor, wf *domain.Workflow) <-chan engineOutcome {
	out := make(chan engineOutcome, 1)
	go func() {
		run, err := engine.New(exec).Run(ctx, wf)
		out <- engineOutcome{run, err}
	}()
	return out
}

func waitOutcome(t *testing.T, out <-chan engineOutcome) engineOutcome {
	t.Helper()
	select {
	case o := <-out:
		return o
	case <-time.After(5 * time.Second):
		t.Fatal("engine did not return after shutdown")
		return engineOutcome{}
	}
}

// The shutdown signal alone cancels the running step's context, and the
// step's fail result does not walk to unclaim.
func TestEngine_ShutdownCancelsStepAndStartsNoFurtherStep(t *testing.T) {
	shutdown := make(chan struct{})
	ctx := engine.WithShutdownSignal(context.Background(), shutdown)
	exec := newRecordingExecutor("develop")

	out := runAsync(ctx, exec, shutdownWorkflow())
	waitStarted(t, exec, "develop")
	close(shutdown)
	o := waitOutcome(t, out)

	require.ErrorIs(t, o.err, engine.ErrDaemonShutdown)
	require.ErrorIs(t, o.err, context.Canceled, "callers testing for cancellation still match")
	assert.Equal(t, domain.RunStateCancelled, o.run.State)
	assert.Equal(t, domain.ShutdownCancelMessage, o.run.ErrorMessage, "hard-stop path carries the marker")
	assert.Equal(t, []string{"develop"}, exec.startedSteps())
	assert.ErrorIs(t, exec.stepErrs["develop"], context.Canceled, "develop's context was cancelled")
}

// The daemon cancels the run context and closes the shutdown signal
// together; whichever the engine sees first, no cleanup step starts.
func TestEngine_ShutdownWithRunCancelSkipsFailWires(t *testing.T) {
	shutdownCtx, shutdown := context.WithCancel(context.Background())
	runCtx, cancelRun := context.WithCancel(shutdownCtx)
	defer cancelRun()
	ctx := engine.WithShutdownSignal(runCtx, shutdownCtx.Done())
	exec := newRecordingExecutor("develop")

	out := runAsync(ctx, exec, shutdownWorkflow())
	waitStarted(t, exec, "develop")
	shutdown() // also cancels runCtx, as the daemon's run contexts derive from it
	o := waitOutcome(t, out)

	require.ErrorIs(t, o.err, engine.ErrDaemonShutdown)
	assert.Equal(t, domain.RunStateCancelled, o.run.State)
	assert.Equal(t, []string{"develop"}, exec.startedSteps(), "unclaim must not start")
}

// A step that ignores cancellation and later reports success does not
// advance the run to its next step.
func TestEngine_ShutdownStepSucceedingLateDoesNotAdvance(t *testing.T) {
	shutdown := make(chan struct{})
	ctx := engine.WithShutdownSignal(context.Background(), shutdown)
	exec := newRecordingExecutor("develop")
	exec.ignoreCancel = true
	exec.result = "success"

	out := runAsync(ctx, exec, shutdownWorkflow())
	waitStarted(t, exec, "develop")
	close(shutdown)
	// Let the engine observe the signal before the step returns.
	time.Sleep(50 * time.Millisecond)
	close(exec.release)
	o := waitOutcome(t, out)

	require.ErrorIs(t, o.err, engine.ErrDaemonShutdown)
	assert.Equal(t, domain.RunStateCancelled, o.run.State)
	assert.Equal(t, []string{"develop"}, exec.startedSteps(), "stage must not start")
}

// A run already stopping gracefully (cloche stop -> unclaim running) is
// hard-stopped by a later shutdown: the cleanup step's context is cancelled.
func TestEngine_ShutdownDuringGracefulCleanupCancelsCleanup(t *testing.T) {
	shutdown := make(chan struct{})
	runCtx, cancelRun := context.WithCancel(context.Background())
	ctx := engine.WithShutdownSignal(runCtx, shutdown)
	exec := newRecordingExecutor("develop", "unclaim")

	out := runAsync(ctx, exec, shutdownWorkflow())
	waitStarted(t, exec, "develop")
	cancelRun() // cloche stop: develop -> fail -> unclaim
	waitStarted(t, exec, "unclaim")
	close(shutdown)
	o := waitOutcome(t, out)

	require.ErrorIs(t, o.err, engine.ErrDaemonShutdown)
	assert.Equal(t, domain.RunStateCancelled, o.run.State)
	assert.Equal(t, []string{"develop", "unclaim"}, exec.startedSteps())
	assert.ErrorIs(t, exec.stepErrs["unclaim"], context.Canceled, "unclaim's context was cancelled")
}

// A run dispatched after shutdown began starts no step at all.
func TestEngine_ShutdownBeforeStartRunsNothing(t *testing.T) {
	shutdown := make(chan struct{})
	close(shutdown)
	exec := newRecordingExecutor()

	run, err := engine.New(exec).Run(engine.WithShutdownSignal(context.Background(), shutdown), shutdownWorkflow())

	require.True(t, errors.Is(err, engine.ErrDaemonShutdown), "err = %v", err)
	assert.Equal(t, domain.RunStateCancelled, run.State)
	assert.Equal(t, domain.ShutdownCancelMessage, run.ErrorMessage, "soft path carries the marker")
	assert.Empty(t, exec.startedSteps())
}
