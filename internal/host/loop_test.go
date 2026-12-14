package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// fakeTaskStore records saved tasks for testing.
type fakeTaskStore struct {
	mu    sync.Mutex
	tasks map[string]*domain.Task
}

func newFakeTaskStore() *fakeTaskStore {
	return &fakeTaskStore{tasks: make(map[string]*domain.Task)}
}

func (f *fakeTaskStore) SaveTask(_ context.Context, t *domain.Task) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *t
	f.tasks[t.ID] = &cp
	return nil
}

func (f *fakeTaskStore) GetTask(_ context.Context, id string) (*domain.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tasks[id]
	if !ok {
		return nil, fmt.Errorf("task %q not found", id)
	}
	cp := *t
	return &cp, nil
}

func (f *fakeTaskStore) ListTasks(_ context.Context, _ string) ([]*domain.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*domain.Task, 0, len(f.tasks))
	for _, t := range f.tasks {
		cp := *t
		out = append(out, &cp)
	}
	return out, nil
}

func (f *fakeTaskStore) ListTasksByIDs(_ context.Context, ids []string) ([]*domain.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*domain.Task, 0, len(ids))
	for _, id := range ids {
		if t, ok := f.tasks[id]; ok {
			cp := *t
			out = append(out, &cp)
		}
	}
	return out, nil
}

var _ ports.TaskStore = (*fakeTaskStore)(nil)

func TestLoop_StartStop(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	var called atomic.Int32

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		called.Add(1)
		// Simulate a run that finds no work (failed = aborted).
		time.Sleep(50 * time.Millisecond)
		return &RunResult{State: domain.RunStateFailed}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
	}, store, runFn)

	if loop.Running() {
		t.Fatal("loop should not be running before Start")
	}

	loop.Start()
	if !loop.Running() {
		t.Fatal("loop should be running after Start")
	}

	// Wait enough time for at least one run to happen.
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	if loop.Running() {
		t.Fatal("loop should not be running after Stop")
	}

	if called.Load() < 1 {
		t.Fatal("expected at least one run to be launched")
	}
}

func TestLoop_OnAttemptComplete_FiresOnTerminalState(t *testing.T) {
	// A real (non-sentinel) task ID is required: completeAttempt looks the
	// attempt up in the store, and the sentinel "" task ID used by a
	// no-assigner loop is never persisted (see createAttemptForTask).
	store := &fakeStore{runs: map[string]*domain.Run{}, attempts: map[string]*domain.Attempt{}}

	assigner := &fakeTaskAssigner{tasks: []Task{{ID: "task-1"}}}

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/attention-test-project",
		MaxConcurrent: 1,
	}, store, runFn)
	loop.SetTaskAssigner(assigner)

	var notified atomic.Int32
	var gotDir atomic.Value
	loop.SetOnAttemptComplete(func(projectDir string) {
		notified.Add(1)
		gotDir.Store(projectDir)
	})

	loop.Start()
	require.Eventually(t, func() bool { return notified.Load() > 0 }, time.Second, time.Millisecond,
		"onAttemptComplete should fire after a run reaches a terminal state")
	loop.Stop()

	dir, _ := gotDir.Load().(string)
	assert.Equal(t, "/tmp/attention-test-project", dir)
}

func TestLoop_OnAttemptFailed_FiresOnlyForFailures(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}, attempts: map[string]*domain.Attempt{}}
	assigner := &fakeTaskAssigner{tasks: []Task{{ID: "task-1"}}}

	state := domain.RunStateFailed
	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		return &RunResult{State: state}, nil
	}
	loop := NewLoop(LoopConfig{ProjectDir: "/tmp/p", MaxConcurrent: 1}, store, runFn)
	loop.SetTaskAssigner(assigner)

	var failedTask atomic.Value
	var n atomic.Int32
	loop.SetOnAttemptFailed(func(projectDir, taskID string) {
		failedTask.Store(taskID)
		n.Add(1)
	})
	loop.Start()
	require.Eventually(t, func() bool { return n.Load() > 0 }, time.Second, time.Millisecond)
	loop.Stop()
	assert.Equal(t, "task-1", failedTask.Load())

	// A successful attempt does not fire it.
	store2 := &fakeStore{runs: map[string]*domain.Run{}, attempts: map[string]*domain.Attempt{}}
	state = domain.RunStateSucceeded
	var m atomic.Int32
	var done atomic.Int32
	loop2 := NewLoop(LoopConfig{ProjectDir: "/tmp/p", MaxConcurrent: 1}, store2, runFn)
	loop2.SetTaskAssigner(&fakeTaskAssigner{tasks: []Task{{ID: "task-2"}}})
	loop2.SetOnAttemptFailed(func(string, string) { m.Add(1) })
	loop2.SetOnAttemptComplete(func(string) { done.Add(1) })
	loop2.Start()
	require.Eventually(t, func() bool { return done.Load() > 0 }, time.Second, time.Millisecond)
	loop2.Stop()
	assert.Zero(t, m.Load())
}

func TestLoop_RampsUpOnSuccess(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	var called atomic.Int32

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		n := called.Add(1)
		time.Sleep(20 * time.Millisecond)
		// First 3 succeed, then fail (no more work).
		if n <= 3 {
			return &RunResult{State: domain.RunStateSucceeded}, nil
		}
		return &RunResult{State: domain.RunStateFailed}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
	}, store, runFn)

	loop.Start()
	// With no backoff between successes, 3 successful + 1 failed should happen fast.
	time.Sleep(300 * time.Millisecond)
	loop.Stop()

	if called.Load() < 4 {
		t.Fatalf("expected at least 4 runs, got %d", called.Load())
	}
}

func TestLoop_DoubleStartIsNoop(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		time.Sleep(100 * time.Millisecond)
		return &RunResult{State: domain.RunStateFailed}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
	}, store, runFn)

	loop.Start()
	loop.Start() // Should be a no-op.
	loop.Stop()
}

// fakeTaskAssigner implements TaskAssigner for testing.
type fakeTaskAssigner struct {
	mu    sync.Mutex
	tasks []Task
	calls int
}

func (f *fakeTaskAssigner) ListTasks(_ context.Context, _ string) ([]Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	result := make([]Task, len(f.tasks))
	copy(result, f.tasks)
	return result, nil
}

func TestLoop_TaskAssigner_PassesTaskID(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	assigner := &fakeTaskAssigner{
		tasks: []Task{
			{ID: "task-1", Title: "Fix bug"},
			{ID: "task-2", Title: "Add feature"},
		},
	}

	var receivedTaskIDs []string
	var mu sync.Mutex

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		mu.Lock()
		receivedTaskIDs = append(receivedTaskIDs, taskID)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  1 * time.Second,
	}, store, runFn)
	loop.SetTaskAssigner(assigner)

	loop.Start()
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	mu.Lock()
	defer mu.Unlock()
	// Should have received task-1 first, then task-2 (task-1 is deduped).
	assert.GreaterOrEqual(t, len(receivedTaskIDs), 2)
	assert.Equal(t, "task-1", receivedTaskIDs[0])
	assert.Equal(t, "task-2", receivedTaskIDs[1])
}

func TestLoop_TaskAssigner_DedupPreventsReassignment(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	assigner := &fakeTaskAssigner{
		tasks: []Task{{ID: "task-1"}},
	}

	var receivedTaskIDs []string
	var mu sync.Mutex

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		mu.Lock()
		receivedTaskIDs = append(receivedTaskIDs, taskID)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  2 * time.Second, // long enough that task-1 won't be reassigned during test
	}, store, runFn)
	loop.SetTaskAssigner(assigner)

	loop.Start()
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	mu.Lock()
	defer mu.Unlock()
	// Only one run should have been launched since task-1 is deduped after first assignment.
	assert.Equal(t, 1, len(receivedTaskIDs))
	assert.Equal(t, "task-1", receivedTaskIDs[0])
}

func TestLoop_TaskAssigner_DedupExpires(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	assigner := &fakeTaskAssigner{
		tasks: []Task{{ID: "task-1"}},
	}

	var receivedTaskIDs []string
	var mu sync.Mutex

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		mu.Lock()
		receivedTaskIDs = append(receivedTaskIDs, taskID)
		mu.Unlock()
		// Run takes longer than dedup timeout, so by the time the run
		// completes the dedup window has already expired and pickTask
		// can re-assign immediately without hitting capacityPollInterval.
		time.Sleep(100 * time.Millisecond)
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  50 * time.Millisecond,
	}, store, runFn)
	loop.SetTaskAssigner(assigner)

	loop.Start()
	time.Sleep(500 * time.Millisecond)
	loop.Stop()

	mu.Lock()
	defer mu.Unlock()
	// With 50ms dedup and 100ms run time, dedup expires before run completes,
	// so task-1 should be assigned multiple times.
	assert.GreaterOrEqual(t, len(receivedTaskIDs), 2, "dedup should have expired, allowing reassignment")
	for _, id := range receivedTaskIDs {
		assert.Equal(t, "task-1", id)
	}
}

func TestLoop_TaskAssigner_NoTasks_BacksOff(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	assigner := &fakeTaskAssigner{
		tasks: nil, // no tasks available
	}

	var called atomic.Int32

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		called.Add(1)
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
	}, store, runFn)
	loop.SetTaskAssigner(assigner)

	loop.Start()
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	// With no tasks, no runs should have been launched.
	assert.Equal(t, int32(0), called.Load())
}

func TestLoop_NoTaskAssigner_EmptyTaskID(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	var receivedTaskID string
	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		receivedTaskID = taskID
		time.Sleep(20 * time.Millisecond)
		return &RunResult{State: domain.RunStateFailed}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
	}, store, runFn)
	// No SetTaskAssigner call — backward compatible mode.

	loop.Start()
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	// Without a task assigner, taskID should be empty.
	assert.Empty(t, receivedTaskID)
}

// --- Three-phase (NewPhaseLoop) tests ---

func TestPhaseLoop_BasicFlow(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	var mainCalls atomic.Int32
	var receivedTaskIDs []string
	var mu sync.Mutex

	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return []Task{
			{ID: "task-1", Status: "open", Title: "Fix bug"},
			{ID: "task-2", Status: "closed", Title: "Done task"},
		}, nil
	}

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		mainCalls.Add(1)
		mu.Lock()
		receivedTaskIDs = append(receivedTaskIDs, taskID)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		return &RunResult{RunID: "run-1", State: domain.RunStateSucceeded}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  2 * time.Second,
	}, store, listTasksFn, mainFn)

	loop.Start()
	time.Sleep(300 * time.Millisecond)
	loop.Stop()

	// Should have picked task-1 (open) and skipped task-2 (closed).
	mu.Lock()
	defer mu.Unlock()
	assert.GreaterOrEqual(t, int(mainCalls.Load()), 1)
	assert.Equal(t, "task-1", receivedTaskIDs[0])
}

func TestPhaseLoop_SkipsClosedTasks(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	var mainCalls atomic.Int32

	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return []Task{
			{ID: "task-1", Status: "closed"},
			{ID: "task-2", Status: "in-progress"},
		}, nil
	}

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		mainCalls.Add(1)
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
	}, store, listTasksFn, mainFn)

	loop.Start()
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	// No open tasks → no main runs.
	assert.Equal(t, int32(0), mainCalls.Load())
}

func TestPhaseLoop_DedupFiltersOpenTasks(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	var receivedTaskIDs []string
	var mu sync.Mutex

	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return []Task{{ID: "task-1", Status: "open"}}, nil
	}

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		mu.Lock()
		receivedTaskIDs = append(receivedTaskIDs, taskID)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  2 * time.Second,
	}, store, listTasksFn, mainFn)

	loop.Start()
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	mu.Lock()
	defer mu.Unlock()
	// With 2s dedup, task-1 should only be assigned once.
	assert.Equal(t, 1, len(receivedTaskIDs))
}

// --- GetTaskSnapshot tests ---

func TestLoop_GetTaskSnapshot_Empty(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		time.Sleep(100 * time.Millisecond)
		return &RunResult{State: domain.RunStateFailed}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
	}, store, runFn)

	snapshot := loop.GetTaskSnapshot()
	assert.Empty(t, snapshot, "snapshot should be empty when no tasks fetched")
}

func TestLoop_GetTaskSnapshot_ReturnsLastTasks(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	tasks := []Task{
		{ID: "task-1", Status: "open", Title: "Fix bug"},
		{ID: "task-2", Status: "closed", Title: "Done task"},
		{ID: "task-3", Status: "open", Title: "Add feature"},
	}

	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return tasks, nil
	}

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		time.Sleep(50 * time.Millisecond)
		return &RunResult{RunID: "run-" + taskID, State: domain.RunStateSucceeded}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  2 * time.Second,
	}, store, listTasksFn, mainFn)

	loop.Start()
	time.Sleep(300 * time.Millisecond)
	loop.Stop()

	snapshot := loop.GetTaskSnapshot()
	assert.Len(t, snapshot, 3, "should return all 3 tasks")

	// task-1 should be assigned (it's open and was picked).
	assert.Equal(t, "task-1", snapshot[0].Task.ID)
	assert.True(t, snapshot[0].Assigned, "task-1 should be assigned")
	assert.NotEmpty(t, snapshot[0].RunID, "task-1 should have a run ID")

	// task-2 is closed — should not be assigned.
	assert.Equal(t, "task-2", snapshot[1].Task.ID)
	assert.False(t, snapshot[1].Assigned, "task-2 (closed) should not be assigned")

	// task-3 should be assigned (it's open and would be picked after task-1).
	assert.Equal(t, "task-3", snapshot[2].Task.ID)
	assert.True(t, snapshot[2].Assigned, "task-3 should be assigned")
}

func TestLoop_GetTaskSnapshot_LegacyWithAssigner(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	assigner := &fakeTaskAssigner{
		tasks: []Task{
			{ID: "task-1", Title: "Fix bug"},
			{ID: "task-2", Title: "Add feature"},
		},
	}

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		time.Sleep(20 * time.Millisecond)
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  2 * time.Second,
	}, store, runFn)
	loop.SetTaskAssigner(assigner)

	loop.Start()
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	snapshot := loop.GetTaskSnapshot()
	assert.Len(t, snapshot, 2, "should return tasks from assigner")
	assert.Equal(t, "task-1", snapshot[0].Task.ID)
	assert.True(t, snapshot[0].Assigned, "task-1 should be assigned")
	assert.Equal(t, "task-2", snapshot[1].Task.ID)
	assert.True(t, snapshot[1].Assigned, "task-2 should be assigned")
}

func TestLoop_GetTaskSnapshot_DedupExpired(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	tasks := []Task{
		{ID: "task-1", Status: "open", Title: "Fix bug"},
	}

	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return tasks, nil
	}

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		return &RunResult{RunID: "run-1", State: domain.RunStateSucceeded}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  10 * time.Millisecond, // very short dedup
	}, store, listTasksFn, mainFn)

	loop.Start()
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	snapshot := loop.GetTaskSnapshot()
	assert.Len(t, snapshot, 1)
	// After dedup expires, the task should show as unassigned in the snapshot
	// (the dedup check in GetTaskSnapshot uses current time).
	// But the run ID may still be recorded from a previous assignment.
	assert.Equal(t, "task-1", snapshot[0].Task.ID)
}

// --- StopOnError tests ---

func TestLoop_StopOnError_StopsOnFailure(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	var called atomic.Int32

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		n := called.Add(1)
		time.Sleep(20 * time.Millisecond)
		if n == 1 {
			return &RunResult{State: domain.RunStateFailed}, nil
		}
		// Subsequent calls should not happen after loop stops.
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		StopOnError:   true,
	}, store, runFn)

	loop.Start()
	// Wait for the first run to fail and stop the loop.
	time.Sleep(300 * time.Millisecond)

	assert.False(t, loop.Running(), "loop should be stopped after failure")

	// Only 1 run should have been launched since the loop stops after.
	assert.Equal(t, int32(1), called.Load(), "only one run should have been launched before stop")
}

func TestLoop_StopOnError_RestartAllowsNewWork(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	var called atomic.Int32
	var restartReady atomic.Bool

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		n := called.Add(1)
		time.Sleep(20 * time.Millisecond)
		if n == 1 {
			return &RunResult{State: domain.RunStateFailed}, nil
		}
		restartReady.Store(true)
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		StopOnError:   true,
	}, store, runFn)

	loop.Start()
	// Wait for the first run to fail and stop the loop.
	time.Sleep(300 * time.Millisecond)

	assert.False(t, loop.Running(), "loop should be stopped after failure")
	assert.Equal(t, int32(1), called.Load())

	// Restart the loop to allow new work.
	loop.Start()

	deadline := time.After(2 * time.Second)
	for !restartReady.Load() {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for restarted run")
		case <-time.After(50 * time.Millisecond):
		}
	}
	loop.Stop()

	// After restart, at least one more run should have been launched.
	assert.GreaterOrEqual(t, called.Load(), int32(2), "restart should allow new runs")
}

func TestLoop_StopOnError_Disabled_ContinuesOnFailure(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	var called atomic.Int32

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		called.Add(1)
		time.Sleep(20 * time.Millisecond)
		return &RunResult{State: domain.RunStateFailed}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		StopOnError:   false, // disabled
	}, store, runFn)

	loop.Start()
	// After first failure, loop backs off for idlePollInterval (2 min), so
	// we can't easily wait for multiple runs. Instead, verify state after
	// the first run: loop should still be running (not stopped).
	time.Sleep(300 * time.Millisecond)

	assert.True(t, loop.Running(), "loop should still be running when stop_on_error is disabled")
	assert.GreaterOrEqual(t, called.Load(), int32(1), "at least one run should have been launched")
	loop.Stop()
}

func TestPhaseLoop_StopOnError_HaltsOnFailure(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	var mainCalls atomic.Int32

	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return []Task{
			{ID: "task-1", Status: "open"},
			{ID: "task-2", Status: "open"},
		}, nil
	}

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		mainCalls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return &RunResult{RunID: "run-" + taskID, State: domain.RunStateFailed}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  2 * time.Second,
		StopOnError:   true,
	}, store, listTasksFn, mainFn)

	loop.Start()
	time.Sleep(300 * time.Millisecond)

	assert.False(t, loop.Running(), "phased loop should be stopped after failure")

	// Only task-1 should have been attempted.
	assert.Equal(t, int32(1), mainCalls.Load())
}

// --- MaxConsecutiveFailures tests ---

func TestLoop_ConsecutiveFailures_RecordAndReset(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	loop := NewLoop(LoopConfig{
		ProjectDir:             "/tmp/test-project",
		MaxConcurrent:          1,
		MaxConsecutiveFailures: 3,
	}, store, func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		return &RunResult{State: domain.RunStateSucceeded}, nil
	})

	// Below threshold — not halted.
	assert.False(t, loop.recordConsecutiveFailure())
	assert.False(t, loop.recordConsecutiveFailure())

	// Third failure reaches threshold.
	assert.True(t, loop.recordConsecutiveFailure())

	// Reset clears the counter.
	loop.resetConsecutiveFailures()
	assert.False(t, loop.recordConsecutiveFailure()) // back to 1
}

func TestLoop_ConsecutiveFailures_HaltsLoopOnThreshold(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	var called atomic.Int32

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		n := called.Add(1)
		time.Sleep(20 * time.Millisecond)
		if n == 1 {
			return &RunResult{State: domain.RunStateFailed}, nil
		}
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	// With MaxConsecutiveFailures=1, behaves like stop_on_error.
	loop := NewLoop(LoopConfig{
		ProjectDir:             "/tmp/test-project",
		MaxConcurrent:          1,
		MaxConsecutiveFailures: 1,
	}, store, runFn)

	loop.Start()
	time.Sleep(300 * time.Millisecond)

	assert.False(t, loop.Running(), "loop should be stopped after 1 consecutive failure")
	assert.Equal(t, int32(1), called.Load())
}

func TestLoop_ConsecutiveFailures_DefaultThreshold(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	// MaxConsecutiveFailures=0 should default to 3.
	loop := NewLoop(LoopConfig{
		ProjectDir:             "/tmp/test-project",
		MaxConcurrent:          1,
		MaxConsecutiveFailures: 0,
	}, store, func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		return &RunResult{State: domain.RunStateSucceeded}, nil
	})

	assert.Equal(t, defaultMaxConsecutiveFailures, loop.config.MaxConsecutiveFailures)
}

func TestLoop_ConsecutiveFailures_SuccessResetsInLoop(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	var called atomic.Int32

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		n := called.Add(1)
		time.Sleep(20 * time.Millisecond)
		// First succeeds (resets counter), second fails and halts (threshold=1).
		if n == 1 {
			return &RunResult{State: domain.RunStateSucceeded}, nil
		}
		return &RunResult{State: domain.RunStateFailed}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:             "/tmp/test-project",
		MaxConcurrent:          1,
		MaxConsecutiveFailures: 1,
	}, store, runFn)

	loop.Start()
	time.Sleep(300 * time.Millisecond)

	assert.False(t, loop.Running(), "loop should be stopped on second run (first failure after success)")
	assert.Equal(t, int32(2), called.Load(), "two runs: one success, one failure")
}

func TestPhaseLoop_ConsecutiveFailures_HaltsAfterThreshold(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	var mainCalls atomic.Int32

	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return []Task{{ID: fmt.Sprintf("task-%d", mainCalls.Load()+1), Status: "open"}}, nil
	}

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		mainCalls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return &RunResult{RunID: "run-" + taskID, State: domain.RunStateFailed}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:             "/tmp/test-project",
		MaxConcurrent:          1,
		DedupTimeout:           50 * time.Millisecond,
		MaxConsecutiveFailures: 1,
	}, store, listTasksFn, mainFn)

	loop.Start()
	time.Sleep(300 * time.Millisecond)

	assert.False(t, loop.Running(), "phased loop should be stopped after consecutive failures")
	assert.Equal(t, int32(1), mainCalls.Load())
}

// --- Attempt tracking tests ---

func TestPhaseLoop_CreatesAttemptOnTaskPick(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	taskStore := newFakeTaskStore()

	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return []Task{{ID: "task-1", Status: "open", Title: "Fix bug"}}, nil
	}

	var receivedAttemptID string
	var mu sync.Mutex

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		mu.Lock()
		receivedAttemptID = attemptID
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		return &RunResult{RunID: "run-1", State: domain.RunStateSucceeded}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  2 * time.Second,
	}, store, listTasksFn, mainFn)
	loop.SetTaskStore(taskStore)

	loop.Start()
	time.Sleep(300 * time.Millisecond)
	loop.Stop()

	// An attempt should have been created.
	require.Equal(t, 1, store.countAttempts(), "expected one attempt to be created")

	mu.Lock()
	aid := receivedAttemptID
	mu.Unlock()

	assert.NotEmpty(t, aid, "attempt ID should be passed to mainFn")

	// The attempt should be completed (succeeded).
	attempts := store.allAttempts()
	require.Len(t, attempts, 1)
	assert.Equal(t, domain.AttemptResultSucceeded, attempts[0].Result)
	assert.Equal(t, "task-1", attempts[0].TaskID)

	// The task record should exist.
	task, err := taskStore.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Equal(t, "Fix bug", task.Title)
}

func TestPhaseLoop_AttemptCompletedAsFailed(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	taskStore := newFakeTaskStore()

	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return []Task{{ID: "task-1", Status: "open"}}, nil
	}

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		return &RunResult{RunID: "run-1", State: domain.RunStateFailed}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  2 * time.Second,
	}, store, listTasksFn, mainFn)
	loop.SetTaskStore(taskStore)

	loop.Start()
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	attempts := store.allAttempts()
	require.Len(t, attempts, 1)
	assert.Equal(t, domain.AttemptResultFailed, attempts[0].Result)
}

func TestLegacyLoop_CreatesAttemptWhenTaskAssignerSet(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	taskStore := newFakeTaskStore()

	assigner := &fakeTaskAssigner{
		tasks: []Task{{ID: "task-1", Title: "Fix bug"}},
	}

	var receivedAttemptID string
	var mu sync.Mutex

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		mu.Lock()
		receivedAttemptID = attemptID
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  2 * time.Second,
	}, store, runFn)
	loop.SetTaskAssigner(assigner)
	loop.SetTaskStore(taskStore)

	loop.Start()
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	mu.Lock()
	aid := receivedAttemptID
	mu.Unlock()

	assert.NotEmpty(t, aid, "attempt ID should be passed to runFn when task assigner is set")
	assert.Equal(t, 1, store.countAttempts(), "one attempt should be created")

	attempts := store.allAttempts()
	require.Len(t, attempts, 1)
	assert.Equal(t, "task-1", attempts[0].TaskID)
	assert.Equal(t, domain.AttemptResultSucceeded, attempts[0].Result)
}

func TestLegacyLoop_NoAttemptWhenNoTaskAssigner(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	var receivedAttemptID string
	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		receivedAttemptID = attemptID
		return &RunResult{State: domain.RunStateFailed}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
	}, store, runFn)
	// No task assigner — task ID is empty. A transient attempt ID is still
	// generated for pool key uniqueness, but no record is persisted.

	loop.Start()
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	assert.NotEmpty(t, receivedAttemptID, "attempt ID should be generated even for sentinel tasks")
	assert.Equal(t, 0, store.countAttempts(), "no attempt records should be created without task assigner")
}

func TestLegacyLoop_AttemptCompletedOnPanic(t *testing.T) {
	// Regression test: if runner panics, the attempt must still be completed
	// (not left permanently stuck as 'running') and the loop must not deadlock.
	store := &fakeStore{runs: map[string]*domain.Run{}}
	taskStore := newFakeTaskStore()

	assigner := &fakeTaskAssigner{
		tasks: []Task{{ID: "task-panic", Title: "Panic task"}},
	}

	var callCount atomic.Int32
	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		n := callCount.Add(1)
		if n == 1 {
			panic("simulated runner panic")
		}
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  50 * time.Millisecond, // short so retry happens quickly
		StopOnError:   true,                  // halts after first failure, allowing Resume to wake it
	}, store, runFn)
	loop.SetTaskAssigner(assigner)
	loop.SetTaskStore(taskStore)

	loop.Start()
	// Wait for the first (panicking) run to complete and the loop to halt.
	time.Sleep(200 * time.Millisecond)
	require.Equal(t, int32(1), callCount.Load(), "first run should have completed (panicked)")

	// The first attempt must be completed even though runner panicked.
	attempts := store.allAttempts()
	require.Len(t, attempts, 1, "one attempt should have been created")
	assert.NotZero(t, attempts[0].EndedAt, "attempt must be completed, not stuck as running after panic")
	assert.Equal(t, domain.AttemptResultFailed, attempts[0].Result, "panicked run should map to failed")

	loop.Stop()
}

func TestLegacyLoop_AttemptCompletedOnRetry(t *testing.T) {
	// Regression test: when a task is retried after dedup expiry, all attempts
	// (including the retry) must be completed.
	store := &fakeStore{runs: map[string]*domain.Run{}}
	taskStore := newFakeTaskStore()

	assigner := &fakeTaskAssigner{
		tasks: []Task{{ID: "task-retry", Title: "Retry task"}},
	}

	var callCount atomic.Int32
	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		n := callCount.Add(1)
		if n == 1 {
			return &RunResult{State: domain.RunStateFailed}, nil
		}
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  50 * time.Millisecond, // short so retry happens quickly after restart
		StopOnError:   true,                  // stops after first failure
	}, store, runFn)
	loop.SetTaskAssigner(assigner)
	loop.SetTaskStore(taskStore)

	loop.Start()
	// Wait for the first run to fail and the loop to stop.
	time.Sleep(200 * time.Millisecond)
	require.Equal(t, int32(1), callCount.Load(), "first run should have completed")
	assert.False(t, loop.Running(), "loop should have stopped after failure")

	// Wait for dedup to expire, then restart the loop to pick up the retry.
	time.Sleep(100 * time.Millisecond)
	loop.Start()
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	require.GreaterOrEqual(t, int(callCount.Load()), 2, "task should have been attempted at least twice")

	attempts := store.allAttempts()
	require.GreaterOrEqual(t, len(attempts), 2, "should have at least 2 attempt records")
	for _, a := range attempts {
		assert.NotZero(t, a.EndedAt, "every attempt must be completed, not stuck as running")
	}
}

func TestPhaseLoop_AttemptCompletedWhenMainReturnsNilResult(t *testing.T) {
	// Regression test: mainFn returning (nil, nil) must not leave the attempt
	// stuck as 'running'. The goroutine used to dereference mainResult without
	// guarding for nil, causing a panic that skipped completeAttempt.
	store := &fakeStore{runs: map[string]*domain.Run{}}
	taskStore := newFakeTaskStore()

	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return []Task{{ID: "task-nil", Status: "open"}}, nil
	}

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		// Return (nil, nil) — valid but unusual; must not orphan the attempt.
		return nil, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  2 * time.Second,
	}, store, listTasksFn, mainFn)
	loop.SetTaskStore(taskStore)

	loop.Start()
	time.Sleep(300 * time.Millisecond)
	loop.Stop()

	attempts := store.allAttempts()
	require.Len(t, attempts, 1)
	// The attempt must be completed (not left as running).
	assert.NotZero(t, attempts[0].EndedAt, "attempt must be completed, not stuck as running")
	assert.Equal(t, domain.AttemptResultFailed, attempts[0].Result, "nil result should map to failed")
}

func TestPhaseLoop_AttemptCompletedOnRetry(t *testing.T) {
	// Regression test: when a task is retried after dedup expiry, both attempts
	// (the first failed one and the retry) must be completed.
	//
	// Use StopOnError=true so the loop halts after the first failure. Then call
	// Resume() to wake it from the 2-minute backoff sleep immediately, allowing
	// the retry to happen within the test window.
	store := &fakeStore{runs: map[string]*domain.Run{}}
	taskStore := newFakeTaskStore()

	var callCount atomic.Int32
	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return []Task{{ID: "task-retry", Status: "open"}}, nil
	}

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		n := callCount.Add(1)
		if n == 1 {
			return &RunResult{State: domain.RunStateFailed}, nil
		}
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  50 * time.Millisecond, // short so retry happens quickly after restart
		StopOnError:   true,                  // stops after first failure
	}, store, listTasksFn, mainFn)
	loop.SetTaskStore(taskStore)

	loop.Start()
	// Wait for the first run to fail and the loop to stop.
	time.Sleep(200 * time.Millisecond)
	require.Equal(t, int32(1), callCount.Load(), "first run should have completed")
	assert.False(t, loop.Running(), "loop should have stopped after failure")

	// Wait for dedup to expire, then restart the loop to pick up the retry.
	time.Sleep(100 * time.Millisecond)
	loop.Start()
	time.Sleep(200 * time.Millisecond)
	loop.Stop()

	require.GreaterOrEqual(t, int(callCount.Load()), 2, "task should have been attempted at least twice")

	attempts := store.allAttempts()
	require.GreaterOrEqual(t, len(attempts), 2, "should have at least 2 attempt records")
	for _, a := range attempts {
		assert.NotZero(t, a.EndedAt, "every attempt must be completed, not stuck as running")
	}
}

// TestCreateAttemptForTask_AlwaysNonEmpty verifies that createAttemptForTask
// always returns a non-empty attempt ID so concurrent tasks each get a unique
// container pool key and KV namespace.
func TestCreateAttemptForTask_AlwaysNonEmpty(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	loop := NewPhaseLoop(LoopConfig{ProjectDir: "/tmp/test"}, store,
		func(_ context.Context, _ string) ([]Task, error) { return nil, nil },
		func(_ context.Context, _ string, _ string, _ string, _ string) (*RunResult, error) {
			return &RunResult{State: domain.RunStateSucceeded}, nil
		},
	)

	// Create two attempts for different tasks.
	id1 := loop.createAttemptForTask("task-A", "Task A", "/tmp/test")
	id2 := loop.createAttemptForTask("task-B", "Task B", "/tmp/test")

	assert.NotEmpty(t, id1, "attempt ID must not be empty")
	assert.NotEmpty(t, id2, "attempt ID must not be empty")
	assert.NotEqual(t, id1, id2, "concurrent tasks must receive distinct attempt IDs")
}

// TestPhaseLoop_ConcurrentTasks_UniqueAttemptIDs verifies that when the loop
// runs multiple tasks concurrently, each task receives a distinct attempt ID.
// This prevents them from sharing the same container pool key.
func TestPhaseLoop_ConcurrentTasks_UniqueAttemptIDs(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	var (
		mu      sync.Mutex
		seenIDs = make(map[string]string) // taskID → attemptID
	)

	tasks := []Task{
		{ID: "task-1", Status: "open"},
		{ID: "task-2", Status: "open"},
	}

	// Always return the same two tasks; dedup prevents re-picking.
	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return tasks, nil
	}

	ready := make(chan struct{})
	var readyOnce sync.Once

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		mu.Lock()
		seenIDs[taskID] = attemptID
		if len(seenIDs) == 2 {
			readyOnce.Do(func() { close(ready) })
		}
		mu.Unlock()
		// Hold the slot until both tasks have started.
		select {
		case <-ready:
		case <-time.After(2 * time.Second):
		}
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-conc",
		MaxConcurrent: 2,
		DedupTimeout:  5 * time.Second,
	}, store, listTasksFn, mainFn)
	// Intentionally no SetAttemptStore — exercises the no-store path.

	loop.Start()
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for both tasks to start")
	}
	loop.Stop()

	mu.Lock()
	defer mu.Unlock()

	require.Len(t, seenIDs, 2, "both tasks should have run concurrently")

	id1, id2 := seenIDs["task-1"], seenIDs["task-2"]
	assert.NotEmpty(t, id1, "task-1 must have a non-empty attempt ID")
	assert.NotEmpty(t, id2, "task-2 must have a non-empty attempt ID")
	assert.NotEqual(t, id1, id2, "concurrent tasks must receive distinct attempt IDs")
}

// TestLoop_PollRelease_FreesSlotForNewTask verifies that a run which calls
// PollCoordinator.ReleaseSlot (as executePollStep does when parking at a poll
// step) gives up its concurrency slot immediately, letting another task start
// even with MaxConcurrent: 1. This is the core fix for "poll steps should not
// hold concurrency slots".
func TestLoop_PollRelease_FreesSlotForNewTask(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	coord := NewPollCoordinator()

	tasks := []Task{
		{ID: "task-1", Status: "open"},
		{ID: "task-2", Status: "open"},
	}
	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return tasks, nil
	}

	parked := make(chan struct{})
	resume := make(chan struct{})
	task2Started := make(chan struct{})

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		switch taskID {
		case "task-1":
			// Simulate parking at a poll step: release the slot, then block
			// until told to reacquire — mirroring executePollStep's
			// ReleaseSlot/ReacquireSlot pair around a real poll decision.
			slot := coord.ReleaseSlot(projectDir)
			close(parked)
			<-resume
			coord.ReacquireSlot(projectDir, "run-task-1", "poll-step", slot)
		case "task-2":
			close(task2Started)
		}
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-poll-release",
		MaxConcurrent: 1,
		DedupTimeout:  5 * time.Second,
	}, store, listTasksFn, mainFn)
	loop.SetPollCoordinator(coord)

	loop.Start()
	defer loop.Stop()

	select {
	case <-parked:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for task-1 to park")
	}

	// With the old behavior (goroutine-alive == slot-held), task-2 could
	// never start while task-1 is still blocked here, since MaxConcurrent is
	// 1. With ReleaseSlot wired in, task-2 should start promptly.
	select {
	case <-task2Started:
	case <-time.After(2 * time.Second):
		t.Fatal("task-2 did not start while task-1 was parked at a poll step — poll step held a concurrency slot")
	}

	close(resume)
}

// TestLoop_PollReacquire_PriorityOverNewTask verifies that a run resuming
// from a poll step (via ReacquireSlot) is granted a freed concurrency slot
// ahead of a brand-new task launch, even though the new task became
// assignable first.
func TestLoop_PollReacquire_PriorityOverNewTask(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	coord := NewPollCoordinator()

	tasks := []Task{
		{ID: "task-1", Status: "open"},
		{ID: "task-2", Status: "open"},
		{ID: "task-3", Status: "open"},
	}
	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return tasks, nil
	}

	parked := make(chan struct{})
	task2Started := make(chan struct{})
	reacquireRequested := make(chan struct{})
	releaseTask2 := make(chan struct{})

	var (
		orderMu sync.Mutex
		order   []string
	)
	record := func(name string) {
		orderMu.Lock()
		order = append(order, name)
		orderMu.Unlock()
	}

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		switch taskID {
		case "task-1":
			slot := coord.ReleaseSlot(projectDir)
			close(parked)
			// Wait until task-2 has taken the freed slot before asking to
			// reacquire, so the request is genuinely queued behind an
			// in-flight run rather than granted immediately.
			<-task2Started
			close(reacquireRequested)
			coord.ReacquireSlot(projectDir, "run-task-1", "poll-step", slot)
			record("task-1")
		case "task-2":
			close(task2Started)
			<-releaseTask2
			record("task-2")
		case "task-3":
			record("task-3")
		}
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-poll-priority",
		MaxConcurrent: 1,
		DedupTimeout:  5 * time.Second,
	}, store, listTasksFn, mainFn)
	loop.SetPollCoordinator(coord)

	loop.Start()
	defer loop.Stop()

	select {
	case <-parked:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for task-1 to park")
	}
	select {
	case <-task2Started:
	case <-time.After(2 * time.Second):
		t.Fatal("task-2 did not start while task-1 was parked")
	}
	select {
	case <-reacquireRequested:
	case <-time.After(2 * time.Second):
		t.Fatal("task-1 never requested to reacquire its slot")
	}

	// Give the loop time to observe the pending reacquire request while
	// task-2 still holds the only slot, then free it.
	time.Sleep(100 * time.Millisecond)
	close(releaseTask2)

	require.Eventually(t, func() bool {
		orderMu.Lock()
		defer orderMu.Unlock()
		return len(order) >= 3
	}, 3*time.Second, 10*time.Millisecond, "expected task-2, task-1, and task-3 to all complete")

	orderMu.Lock()
	defer orderMu.Unlock()
	// task-2 must finish first (it held the only slot). Once it frees the
	// slot, task-1's queued resume must be granted before task-3 — a
	// brand-new task launch — gets a chance to start.
	assert.Equal(t, []string{"task-2", "task-1", "task-3"}, order)
}

func TestLoop_Stop_PreventsNewWork(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	var called atomic.Int32
	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test",
		MaxConcurrent: 1,
	}, store, func(_ context.Context, _ string, _ string, _ string) (*RunResult, error) {
		called.Add(1)
		time.Sleep(20 * time.Millisecond)
		return &RunResult{State: domain.RunStateSucceeded}, nil
	})

	// Stop before starting — should be a no-op that leaves the loop not running.
	loop.Stop()
	assert.False(t, loop.Running(), "loop should not be running before Start()")

	loop.Start()
	time.Sleep(100 * time.Millisecond)
	loop.Stop()

	assert.False(t, loop.Running(), "loop should be stopped after Stop()")
}

// TestLoop_DrivePollSteps_TriggersOnTick verifies that the orchestration loop
// calls DrivePolls on its PollCoordinator on each tick. We register a session
// with a fast interval and verify the poll fires within a reasonable time.
func TestLoop_DrivePollSteps_TriggersOnTick(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	coord := NewPollCoordinator()

	// invokeFn returns "approved" immediately.
	var callCount atomic.Int32
	invokeFn := func(ctx context.Context) (string, error) {
		callCount.Add(1)
		return "approved", nil
	}

	// Register a session with a very short interval so the first DrivePolls call
	// triggers it immediately.
	interval := 10 * time.Millisecond
	resultCh := coord.Register("run-test", "review", invokeFn, interval)

	// Create a loop that does nothing (runFn just sleeps), but drives polls.
	loop := NewLoop(LoopConfig{
		ProjectDir:             "/tmp/test-poll-step",
		MaxConcurrent:          1,
		MaxConsecutiveFailures: 100,
	}, store, func(ctx context.Context, _ string, _ string, _ string) (*RunResult, error) {
		// Block until context is cancelled so the loop stays alive.
		<-ctx.Done()
		return &RunResult{State: domain.RunStateFailed}, nil
	})
	loop.SetPollCoordinator(coord)
	loop.Start()
	defer loop.Stop()

	// Wait for the coordinator to deliver the result.
	select {
	case result := <-resultCh:
		assert.Equal(t, "approved", result)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for loop to drive poll step")
	}

	assert.Equal(t, int32(1), callCount.Load())
}

// TestLoop_DrivePollSteps_RespectInterval verifies that the loop-driven
// coordinator respects the polling interval: a session is not polled until at
// least interval has passed since the last poll.
func TestLoop_DrivePollSteps_RespectInterval(t *testing.T) {
	coord := NewPollCoordinator()

	var callCount atomic.Int32
	// invokeFn is pending for the first call, returns a decision on the second.
	invokeFn := func(ctx context.Context) (string, error) {
		n := callCount.Add(1)
		if n >= 2 {
			return "approved", nil
		}
		return "", nil // pending
	}

	// Use a long interval so we can verify it is respected.
	interval := 100 * time.Millisecond
	ch := coord.Register("run1", "review", invokeFn, interval)

	// First DrivePolls triggers immediately (lastPollAt = now - interval).
	coord.DrivePolls(context.Background(), nil)

	// Wait for first poll to complete (pending).
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, int32(1), callCount.Load(), "first poll should have run")

	// Drive again immediately — interval hasn't elapsed, should not trigger.
	coord.DrivePolls(context.Background(), nil)
	time.Sleep(10 * time.Millisecond)
	assert.Equal(t, int32(1), callCount.Load(), "second poll should not have triggered yet")

	// Wait for interval to elapse.
	time.Sleep(interval)

	// Now DrivePolls should trigger the second poll.
	coord.DrivePolls(context.Background(), nil)
	select {
	case result := <-ch:
		assert.Equal(t, "approved", result)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for second poll result")
	}
	assert.Equal(t, int32(2), callCount.Load())
}

// TestLoop_SetPollCoordinator verifies that SetPollCoordinator wires the
// coordinator into the loop and drivePollSteps is a no-op without one.
func TestLoop_SetPollCoordinator_NoOpWhenNil(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test",
		MaxConcurrent: 1,
	}, store, func(_ context.Context, _ string, _ string, _ string) (*RunResult, error) {
		return &RunResult{State: domain.RunStateFailed}, nil
	})
	// No coordinator set — drivePollSteps should be a no-op (no panic).
	loop.drivePollSteps()
}

// TestPhaseLoop_Once_LaunchesOneTaskThenStops verifies once mode: with multiple
// open tasks available, the loop launches exactly one and stops itself, while
// the launched run continues to completion.
func TestPhaseLoop_Once_LaunchesOneTaskThenStops(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	var mainCalls atomic.Int32
	mainDone := make(chan struct{})

	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return []Task{
			{ID: "task-1", Status: "open", Title: "First"},
			{ID: "task-2", Status: "open", Title: "Second"},
		}, nil
	}

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		mainCalls.Add(1)
		// Outlive the loop stop to prove the launched run keeps going.
		time.Sleep(100 * time.Millisecond)
		close(mainDone)
		return &RunResult{RunID: "run-once", State: domain.RunStateSucceeded}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 2,
		Once:          true,
	}, store, listTasksFn, mainFn)

	loop.Start()

	// The loop should stop itself promptly after launching one task.
	require.Eventually(t, func() bool { return !loop.Running() }, 2*time.Second, 10*time.Millisecond,
		"once-mode loop should stop itself after launching a task")

	// The launched run continues past the stop.
	select {
	case <-mainDone:
	case <-time.After(2 * time.Second):
		t.Fatal("launched run did not complete after loop stopped")
	}

	// Give any (erroneous) second launch a chance to happen, then assert one.
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, int32(1), mainCalls.Load(), "once mode should launch exactly one task")
}

// TestPhaseLoop_Once_NoTasks_Stops verifies once mode stops the loop without
// launching anything when no task is assignable on the first pass.
func TestPhaseLoop_Once_NoTasks_Stops(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}

	var mainCalls atomic.Int32

	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return []Task{{ID: "task-1", Status: "closed"}}, nil
	}

	mainFn := func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		mainCalls.Add(1)
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		Once:          true,
	}, store, listTasksFn, mainFn)

	loop.Start()

	require.Eventually(t, func() bool { return !loop.Running() }, 2*time.Second, 10*time.Millisecond,
		"once-mode loop should stop itself when nothing is assignable")
	assert.Equal(t, int32(0), mainCalls.Load())
}

// TestLoop_StopOnError_CancelledRunKeepsLoopRunning verifies that a run
// stopped on request (cloche stop) doesn't halt a stop_on_error loop: it is a
// deliberate act, not an unrecovered error.
func TestLoop_StopOnError_CancelledRunKeepsLoopRunning(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	var called atomic.Int32

	runFn := func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error) {
		n := called.Add(1)
		time.Sleep(20 * time.Millisecond)
		if n == 1 {
			return &RunResult{State: domain.RunStateCancelled}, nil
		}
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	loop := NewLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		StopOnError:   true,
	}, store, runFn)

	loop.Start()
	defer loop.Stop()
	time.Sleep(300 * time.Millisecond)

	assert.True(t, loop.Running(), "a cancelled run must not stop the loop")
	assert.Greater(t, called.Load(), int32(1), "the loop goes on to launch more work")
}

type countingAttemptIDStore struct {
	*fakeStore
	id string
}

func (s countingAttemptIDStore) NextAttemptID(context.Context) (string, error) { return s.id, nil }

func TestCreateAttemptForTask_UsesStoreAllocatedID(t *testing.T) {
	store := countingAttemptIDStore{fakeStore: &fakeStore{runs: map[string]*domain.Run{}}, id: "zz01"}
	loop := NewPhaseLoop(LoopConfig{ProjectDir: "/tmp/test"}, store,
		func(_ context.Context, _ string) ([]Task, error) { return nil, nil },
		func(_ context.Context, _ string, _ string, _ string, _ string) (*RunResult, error) {
			return &RunResult{State: domain.RunStateSucceeded}, nil
		},
	)

	assert.Equal(t, "zz01", loop.createAttemptForTask("task-A", "Task A", "/tmp/test"))
}

func TestPickTaskFromPhase_CarriesTaskRepos(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	loop := NewPhaseLoop(LoopConfig{ProjectDir: "/tmp/test"}, store,
		func(_ context.Context, _ string) ([]Task, error) {
			return []Task{{ID: "t1", Title: "T", Status: "open", Repos: []string{"pickup"}}}, nil
		},
		func(_ context.Context, _ string, _ string, _ string, _ string) (*RunResult, error) {
			return &RunResult{State: domain.RunStateSucceeded}, nil
		},
	)

	id, _, repos, ok := loop.pickTaskFromPhase(false)

	assert.True(t, ok)
	assert.Equal(t, "t1", id)
	assert.Equal(t, []string{"pickup"}, repos)
}

func TestParseTasksJSONL_ReadsRepos(t *testing.T) {
	tasks, err := ParseTasksJSONL(`{"id":"a","status":"open","repos":["pickup","anarkana"]}` + "\n" + `{"id":"b","status":"open"}`)

	assert.NoError(t, err)
	assert.Equal(t, []string{"pickup", "anarkana"}, tasks[0].Repos)
	assert.Empty(t, tasks[1].Repos)
}

func TestRunnerAttemptRepos_AttributesRunToSelectedRepos(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	assert.NoError(t, store.SaveAttempt(context.Background(), &domain.Attempt{ID: "at01", Repos: []string{"pickup"}}))
	r := &Runner{Store: store}

	assert.Equal(t, []string{"pickup"}, r.attemptRepos(context.Background(), "at01"))
	assert.Nil(t, r.attemptRepos(context.Background(), "none"))
	assert.Nil(t, r.attemptRepos(context.Background(), ""))
}

type repoErrorStore struct {
	*fakeStore
	reason string
}

func (s repoErrorStore) GetContextKey(_ context.Context, _, _, _, key string) (string, bool, error) {
	if key == domain.RepoErrorKey && s.reason != "" {
		return s.reason, true, nil
	}
	return "", false, nil
}

func TestDescribeFailure_NamesTheRepoProblem(t *testing.T) {
	run := domain.NewRun("r1", "main")
	run.RecordStepComplete("inner", "fail")
	ctx := context.Background()

	with := &Runner{Store: repoErrorStore{fakeStore: &fakeStore{}, reason: `unknown repo "pikcup"`}}
	assert.Contains(t, with.describeFailure(ctx, run, "r1"), `unknown repo "pikcup"`)

	without := &Runner{Store: repoErrorStore{fakeStore: &fakeStore{}}}
	assert.NotContains(t, without.describeFailure(ctx, run, "r1"), "unknown repo")
}

func TestPhaseLoop_LaunchGateHoldsAndResumes(t *testing.T) {
	old := gateRecheckInterval
	gateRecheckInterval = 20 * time.Millisecond
	defer func() { gateRecheckInterval = old }()

	store := &fakeStore{runs: map[string]*domain.Run{}}
	var mainCalls atomic.Int32
	listTasksFn := func(ctx context.Context, projectDir string) ([]Task, error) {
		return []Task{{ID: "task-1", Status: "open"}}, nil
	}
	mainFn := func(ctx context.Context, projectDir, taskID, _ string, attemptID string) (*RunResult, error) {
		mainCalls.Add(1)
		return &RunResult{RunID: "run-1", State: domain.RunStateSucceeded}, nil
	}
	loop := NewPhaseLoop(LoopConfig{
		ProjectDir:    "/tmp/test-project",
		MaxConcurrent: 1,
		DedupTimeout:  2 * time.Second,
	}, store, listTasksFn, mainFn)

	var blocked atomic.Bool
	blocked.Store(true)
	loop.SetLaunchGate(blocked.Load)

	loop.Start()
	defer loop.Stop()

	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, int32(0), mainCalls.Load(), "gate closed: nothing may launch")

	blocked.Store(false)
	assert.Eventually(t, func() bool { return mainCalls.Load() > 0 }, 3*time.Second, 10*time.Millisecond,
		"launching resumes on its own once the gate opens")
}

func TestSlotLaunchMode(t *testing.T) {
	cases := []struct {
		name                     string
		inFlight, max, emergency int
		want                     launchMode
	}{
		{"free ordinary slot", 4, 5, 1, launchAnyOpen},
		{"full, emergency free", 5, 5, 1, launchUrgent},
		{"emergency in flight blocks ordinary", 5, 5, 1, launchUrgent},
		{"all full", 6, 5, 1, launchNone},
		{"emergency off", 5, 5, 0, launchNone},
		{"negative emergency is off", 5, 5, -2, launchNone},
		{"empty", 0, 1, 0, launchAnyOpen},
		{"two emergency slots", 6, 5, 2, launchUrgent},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, slotLaunchMode(c.inFlight, c.max, c.emergency), c.name)
	}
}

func TestTaskIsUrgent(t *testing.T) {
	zero, two := 0, 2
	assert.True(t, Task{Priority: &zero}.IsUrgent())
	assert.False(t, Task{Priority: &two}.IsUrgent())
	assert.True(t, Task{Labels: []string{"x", "urgent"}}.IsUrgent())
	assert.False(t, Task{}.IsUrgent())
	tasks, err := ParseTasksJSONL(`{"id":"a","priority":0}` + "\n" + `{"id":"b","labels":["urgent"]}` + "\n" + `{"id":"c"}`)
	assert.NoError(t, err)
	assert.True(t, tasks[0].IsUrgent())
	assert.True(t, tasks[1].IsUrgent())
	assert.False(t, tasks[2].IsUrgent())
}

func TestPickTaskFromPhase_UrgentFirstAndUrgentOnly(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	newLoop := func() *Loop {
		return NewPhaseLoop(LoopConfig{ProjectDir: "/tmp/test"}, store,
			func(_ context.Context, _ string) ([]Task, error) {
				return []Task{
					{ID: "a", Status: "open"},
					{ID: "b", Status: "open", Labels: []string{"urgent"}},
				}, nil
			},
			func(_ context.Context, _ string, _ string, _ string, _ string) (*RunResult, error) {
				return &RunResult{State: domain.RunStateSucceeded}, nil
			})
	}
	id, _, _, ok := newLoop().pickTaskFromPhase(false)
	assert.True(t, ok)
	assert.Equal(t, "b", id)

	id, _, _, ok = newLoop().pickTaskFromPhase(true)
	assert.True(t, ok)
	assert.Equal(t, "b", id)

	l := NewPhaseLoop(LoopConfig{ProjectDir: "/tmp/test"}, store,
		func(_ context.Context, _ string) ([]Task, error) {
			return []Task{{ID: "a", Status: "open"}}, nil
		}, nil)
	_, _, _, ok = l.pickTaskFromPhase(true)
	assert.False(t, ok)
}

func TestLoop_SetMaxConcurrent(t *testing.T) {
	l := NewPhaseLoop(LoopConfig{ProjectDir: "/p", MaxConcurrent: 3}, nil, nil, nil)
	if l.MaxConcurrent() != 3 {
		t.Fatalf("configured cap = %d, want 3", l.MaxConcurrent())
	}
	l.SetMaxConcurrent(5)
	if l.MaxConcurrent() != 5 {
		t.Fatalf("cap after raise = %d, want 5", l.MaxConcurrent())
	}
	l.SetMaxConcurrent(0) // below the minimum: ignored
	if l.MaxConcurrent() != 5 {
		t.Fatalf("cap after invalid set = %d, want 5", l.MaxConcurrent())
	}
}

func TestLoop_LoweredCap_KeepsActiveRunsAndBlocksNewStartsUntilBelowIt(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	ids := []string{"t-1", "t-2", "t-3", "t-4"}
	listTasksFn := func(context.Context, string) ([]Task, error) {
		var ts []Task
		for _, id := range ids {
			ts = append(ts, Task{ID: id, Status: "open"})
		}
		return ts, nil
	}
	var finished atomic.Int32
	starts := make(chan string, len(ids))
	release := map[string]chan struct{}{}
	for _, id := range ids {
		release[id] = make(chan struct{})
	}
	mainFn := func(_ context.Context, _, taskID, _, _ string) (*RunResult, error) {
		starts <- taskID
		<-release[taskID]
		finished.Add(1)
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}
	loop := NewPhaseLoop(LoopConfig{ProjectDir: "/tmp/lowered", MaxConcurrent: 3, DedupTimeout: time.Minute}, store, listTasksFn, mainFn)
	loop.Start()
	defer loop.Stop()
	require.Eventually(t, func() bool { return len(starts) == 3 }, 5*time.Second, 10*time.Millisecond)

	loop.SetMaxConcurrent(1)
	// The three active runs keep running; the fourth task waits.
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, int32(0), finished.Load())
	assert.Len(t, starts, 3)

	// Two runs still active, then one: neither is below the cap of 1.
	for i, id := range []string{"t-1", "t-2"} {
		close(release[id])
		require.Eventually(t, func() bool { return finished.Load() == int32(i+1) }, 5*time.Second, 10*time.Millisecond)
		time.Sleep(300 * time.Millisecond)
		assert.Len(t, starts, 3, "a new run started with %s released", id)
	}
	// None active: the fourth task starts.
	close(release["t-3"])
	require.Eventually(t, func() bool { return len(starts) == 4 }, 5*time.Second, 10*time.Millisecond)
	close(release["t-4"])
}

// runGoroutines counts goroutines launched by the loop for task runs.
func runGoroutines() int {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	n := 0
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, "(*Loop).runPhased.func") {
			n++
		}
	}
	return n
}

func TestLoop_StopAfterRaisedCap_DoesNotLeakRunGoroutines(t *testing.T) {
	store := &fakeStore{runs: map[string]*domain.Run{}}
	const raised = 6

	listTasksFn := func(context.Context, string) ([]Task, error) {
		// The trigger task comes first so it holds one of the small cap's
		// slots; its completion is what wakes the loop to rescan.
		ts := []Task{{ID: "trigger", Status: "open"}}
		for i := 0; i < raised; i++ {
			ts = append(ts, Task{ID: fmt.Sprintf("task-%d", i), Status: "open"})
		}
		return ts, nil
	}
	var started atomic.Int32
	release := make(chan struct{})
	releaseTrigger := make(chan struct{})
	mainFn := func(_ context.Context, _, taskID, _, _ string) (*RunResult, error) {
		started.Add(1)
		if taskID == "trigger" {
			<-releaseTrigger
		} else {
			<-release
		}
		return &RunResult{State: domain.RunStateSucceeded}, nil
	}

	// Other tests in the package may leave their own run goroutines behind.
	baseline := runGoroutines()
	loop := NewPhaseLoop(LoopConfig{ProjectDir: "/tmp/leak", MaxConcurrent: 2, DedupTimeout: time.Minute}, store, listTasksFn, mainFn)
	loop.Start()
	// The completions buffer is sized from the cap at start, so raise it only
	// once the loop is running with the small cap.
	require.Eventually(t, func() bool { return started.Load() == 2 }, 5*time.Second, 10*time.Millisecond)
	loop.SetMaxConcurrent(raised)
	// A full loop only rescans on a completion or its next tick, so finish
	// the trigger run to make it use the raised cap: `raised` runs remain.
	close(releaseTrigger)
	require.Eventually(t, func() bool { return started.Load() == raised+1 }, 5*time.Second, 10*time.Millisecond)

	loop.Stop()
	close(release)
	assert.Eventually(t, func() bool { return runGoroutines() <= baseline }, 5*time.Second, 10*time.Millisecond,
		"run goroutines blocked sending their completion after the loop stopped")
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// The start line of the loop log shows the runtime cap, not the configured one.
func TestLoop_StartLogShowsRaisedCap(t *testing.T) {
	var buf syncBuf
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	loop := NewPhaseLoop(LoopConfig{ProjectDir: t.TempDir(), MaxConcurrent: 2, DedupTimeout: time.Hour},
		newSQLiteStore(t),
		func(context.Context, string) ([]Task, error) { return nil, nil },
		func(context.Context, string, string, string, string) (*RunResult, error) {
			return &RunResult{State: "succeeded"}, nil
		})
	loop.SetMaxConcurrent(6)
	loop.Start()
	defer loop.Stop()

	require.Eventually(t, func() bool {
		return strings.Contains(buf.String(), "orchestration loop: started for")
	}, 10*time.Second, 10*time.Millisecond)
	assert.Contains(t, buf.String(), "max_concurrent=6,")
}

func pickWithRuns(t *testing.T, tasks []Task, runs []*domain.Run) (string, bool) {
	t.Helper()
	store := &occupancyStore{fakeStore: &fakeStore{runs: map[string]*domain.Run{}},
		projectRuns: map[string][]*domain.Run{"/tmp/test": runs}}
	l := NewPhaseLoop(LoopConfig{ProjectDir: "/tmp/test"}, store,
		func(_ context.Context, _ string) ([]Task, error) { return tasks, nil }, nil)
	id, _, _, ok := l.pickTaskFromPhase(false)
	return id, ok
}

func TestPickTaskFromPhase_SkipsTaskWithActiveRun(t *testing.T) {
	cases := map[domain.RunState]bool{
		domain.RunStatePending:   false,
		domain.RunStateRunning:   false,
		domain.RunStateWaiting:   false,
		domain.RunStateParked:    true,
		domain.RunStateSucceeded: true,
		domain.RunStateFailed:    true,
		domain.RunStateCancelled: true,
	}
	for state, dispatched := range cases {
		t.Run(string(state), func(t *testing.T) {
			id, ok := pickWithRuns(t, []Task{{ID: "T", Status: "open"}},
				[]*domain.Run{{ID: "r1", TaskID: "T", AttemptID: "k4fj", State: state}})
			assert.Equal(t, dispatched, ok)
			if dispatched {
				assert.Equal(t, "T", id)
			}
		})
	}
}

func TestPickTaskFromPhase_ActiveRunOfOtherAttemptBlocks(t *testing.T) {
	_, ok := pickWithRuns(t, []Task{{ID: "T", Status: "open"}}, []*domain.Run{
		{ID: "r1", TaskID: "T", AttemptID: "qdhg", State: domain.RunStateCancelled},
		{ID: "r2", TaskID: "T", AttemptID: "k4fj", State: domain.RunStateRunning},
	})
	assert.False(t, ok)
}

func TestPickTaskFromPhase_ActiveRunBlocksOnlyItsTask(t *testing.T) {
	id, ok := pickWithRuns(t,
		[]Task{{ID: "T1", Status: "open"}, {ID: "T2", Status: "open"}},
		[]*domain.Run{{ID: "r1", TaskID: "T1", AttemptID: "a", State: domain.RunStateRunning}})
	assert.True(t, ok)
	assert.Equal(t, "T2", id)
}

func TestPickTaskFromPhase_ActiveRunLookupErrorFailsClosedForOnePoll(t *testing.T) {
	store := &occupancyStore{fakeStore: &fakeStore{runs: map[string]*domain.Run{}},
		projectRuns: map[string][]*domain.Run{}, activeErr: errors.New("db down")}
	l := NewPhaseLoop(LoopConfig{ProjectDir: "/tmp/test"}, store,
		func(_ context.Context, _ string) ([]Task, error) {
			return []Task{{ID: "T", Status: "open"}}, nil
		}, nil)

	id, _, _, ok := l.pickTaskFromPhase(false)
	assert.False(t, ok)
	assert.Empty(t, id)
	l.dedupMu.Lock()
	assert.NotContains(t, l.dedup, "T")
	l.dedupMu.Unlock()

	store.activeErr = nil
	id, _, _, ok = l.pickTaskFromPhase(false)
	assert.True(t, ok)
	assert.Equal(t, "T", id)
}
