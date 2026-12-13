package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

type stubStatusRuns StatusSnapshot

func (s stubStatusRuns) StatusRuns(context.Context) StatusSnapshot { return StatusSnapshot(s) }

func getStatus(t *testing.T, opts ...HandlerOption) string {
	t.Helper()
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	h, err := NewHandler(store, store, opts...)
	require.NoError(t, err)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, http.StatusOK, w.Code)
	return w.Body.String()
}

func TestStatusPage_ProgressAndAttempt(t *testing.T) {
	body := getStatus(t, WithStatusRuns(stubStatusRuns{Slots: 3, Running: []StatusRunningRun{
		{TaskTitle: "T", TaskID: "t-1", Project: "p", Workflow: "develop", CurrentStep: "test", InStep: 90 * time.Second, Attempt: 1, Tokens: 950, Elapsed: 5 * time.Minute},
		{TaskTitle: "U", TaskID: "t-2", Project: "p", Workflow: "develop", RunID: "run-9", Attempt: 3},
	}}))
	assert.Contains(t, body, `Running <span class="sec-count">2 of 3 slots</span>`)
	assert.NotContains(t, body, "Progress")
	assert.NotContains(t, body, "Step 3 of")
	assert.Regexp(t, `<span class="mono">1m</span>\s*<span class="mono">5m</span>`, body)
	assert.Contains(t, body, "First attempt")
	assert.Contains(t, body, "Retry · attempt 3")
	assert.Contains(t, body, `<span class="mono">1m</span>`)
	assert.Contains(t, body, `<span class="num">950</span>`)
	// Only a row with a real run id points Cancel at the stop endpoint.
	assert.Contains(t, body, `data-stop-url="/api/runs/run-9/stop"`)
	assert.Contains(t, body, `data-stop-url=""`)
	assert.NotContains(t, body, "Queued 1")
}

func TestStatusPage_EmptyStateOffersNextAction(t *testing.T) {
	body := getStatus(t, WithStatusRuns(stubStatusRuns{Slots: 5}))
	assert.Contains(t, body, "0 of 5 slots")
	assert.Contains(t, body, `href="/system"`)
	assert.Contains(t, body, "Review project loops")
	assert.NotContains(t, body, "data-cancel-target")
	assert.NotContains(t, body, "status-head")
}

func TestFormatWaitAndTokens(t *testing.T) {
	assert.Equal(t, "45s", formatWait(45*time.Second))
	assert.Equal(t, "3m", formatWait(3*time.Minute+20*time.Second))
	assert.Equal(t, "1h 05m", formatWait(65*time.Minute))
	assert.Equal(t, "950", formatTokens(950))
	assert.Equal(t, "118.8k", formatTokens(118800))
}

// ---- live data: real sqlite store and domain types; only the loop's
// in-memory occupancy (a daemon object) is stubbed. ----

type stubOccupancy struct{ snaps map[string]LoopOccupancy }

func (o stubOccupancy) LoopOccupancySnapshot(dir string) (LoopOccupancy, bool) {
	s, ok := o.snaps[dir]
	return s, ok
}
func (o stubOccupancy) AllLoopOccupancy() []ProjectOccupancy {
	var out []ProjectOccupancy
	for d := range o.snaps {
		out = append(out, ProjectOccupancy{ProjectDir: d})
	}
	return out
}

type liveFixture struct {
	t     *testing.T
	store *sqlite.Store
	dir   string
	occ   LoopOccupancy
}

func newLiveFixture(t *testing.T) *liveFixture {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	dir := filepath.Join(t.TempDir(), "myapp")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	wf := `workflow develop {
  step code { run = "true"
    results = [success, fail] }
  step test { run = "true"
    results = [success, fail] }
  step ship { run = "true"
    results = [success, fail] }
  code:success -> test
  code:fail -> abort
  test:success -> ship
  test:fail -> code
  ship:success -> done
  ship:fail -> abort
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "develop.cloche"), []byte(wf), 0o644))
	return &liveFixture{t: t, store: store, dir: dir, occ: LoopOccupancy{MaxConcurrency: 4}}
}

// run records a running run in a slot; attempts is how many attempts the task has had.
func (f *liveFixture) run(id, taskID, title string, attempts int, active string, execs ...*domain.StepExecution) {
	ctx := context.Background()
	require.NoError(f.t, f.store.SaveTask(ctx, &domain.Task{ID: taskID, Title: title, Source: domain.TaskSourceExternal, ProjectDir: f.dir, CreatedAt: time.Now()}))
	var attID string
	for i := 1; i <= attempts; i++ {
		attID = taskID + "-att" + string(rune('0'+i))
		require.NoError(f.t, f.store.SaveAttempt(ctx, &domain.Attempt{ID: attID, TaskID: taskID, StartedAt: time.Now().Add(time.Duration(i-attempts-10) * time.Minute), Result: domain.AttemptResultRunning}))
	}
	r := domain.NewRun(id, "develop")
	r.ProjectDir, r.TaskID, r.AttemptID, r.State, r.StartedAt = f.dir, taskID, attID, domain.RunStateRunning, time.Now().Add(-10*time.Minute)
	r.ActiveSteps = []string{active}
	require.NoError(f.t, f.store.CreateRun(ctx, r))
	for _, e := range execs {
		require.NoError(f.t, f.store.SaveCapture(ctx, id, e))
	}
	f.occ.Slots = append(f.occ.Slots, OccupancySlot{Index: len(f.occ.Slots), RunID: id, TaskID: taskID, CurrentStep: active})
}

func (f *liveFixture) get() string {
	h, err := NewHandler(f.store, f.store, WithTaskStore(f.store),
		WithOccupancyProvider(stubOccupancy{snaps: map[string]LoopOccupancy{f.dir: f.occ}}))
	require.NoError(f.t, err)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	require.Equal(f.t, http.StatusOK, w.Code)
	return w.Body.String()
}

func done(step, result string, in, out int64) *domain.StepExecution {
	now := time.Now()
	e := &domain.StepExecution{StepName: step, Result: result, StartedAt: now.Add(-5 * time.Minute), CompletedAt: now.Add(-4 * time.Minute)}
	if in+out > 0 {
		e.Usage = &domain.TokenUsage{InputTokens: in, OutputTokens: out, AgentName: "claude"}
	}
	return e
}

func TestStatusPage_LiveRunningRun(t *testing.T) {
	f := newLiveFixture(t)
	f.run("run-1", "task-1", "Fix the bug", 1, "test",
		done("code", "success", 1000, 500),
		&domain.StepExecution{StepName: "test", StartedAt: time.Now().Add(-4 * time.Minute)})
	body := f.get()

	assert.Contains(t, body, `Running <span class="sec-count">1 of 4 slots</span>`)
	assert.Contains(t, body, "Fix the bug")
	assert.Contains(t, body, `task-1 · <a class="proj-link" href="/myapp">myapp</a>`)
	assert.Contains(t, body, `<span>develop</span>`)
	assert.NotContains(t, body, "Step 2 of 3")
	assert.NotContains(t, body, `class="seg`)
	assert.Contains(t, body, `<span class="mono">4m</span>`)
	assert.Contains(t, body, "First attempt")
	assert.Contains(t, body, `<span class="num">1.5k</span>`)
	assert.Contains(t, body, `data-stop-url="/api/runs/run-1/stop"`)
	assert.Contains(t, body, `<a class="lnk task-logs-link" href="/myapp/tasks/task-1/runs/run-1?tab=logs"`)
}

func TestStatusPage_LiveElapsedWithoutLaterRunIsTheAttemptsAge(t *testing.T) {
	f := newLiveFixture(t)
	f.run("run-1", "task-1", "Fix", 1, "test",
		&domain.StepExecution{StepName: "test", StartedAt: time.Now().Add(-20 * time.Second)})
	body := f.get()
	// The fixture attempt and run both started 10 minutes ago; the step 20 seconds ago.
	assert.Regexp(t, `<span class="mono">20s</span>\s*<span class="mono">10m</span>`, body)
}

func TestStatusPage_LiveElapsedUsesAttemptStartNotRunStart(t *testing.T) {
	f := newLiveFixture(t)
	f.run("run-1", "task-1", "Fix", 1, "test")
	// The attempt began 10m ago; move its run to 1m ago.
	ctx := context.Background()
	r, err := f.store.GetRun(ctx, "run-1")
	require.NoError(t, err)
	r.StartedAt = time.Now().Add(-time.Minute)
	require.NoError(t, f.store.UpdateRun(ctx, r))
	assert.Regexp(t, `<span class="mono">10m</span>`, f.get())
}

func TestAttemptStart_FallsBackToRunStart(t *testing.T) {
	runStart := time.Now().Add(-4 * time.Minute)
	attStart := time.Now().Add(-10 * time.Minute)
	run := &domain.Run{AttemptID: "a2", StartedAt: runStart}
	task := &domain.Task{Attempts: []*domain.Attempt{{ID: "a1", StartedAt: attStart.Add(-time.Hour)}, {ID: "a2", StartedAt: attStart}}}
	assert.Equal(t, attStart, attemptStart(task, run))
	assert.Equal(t, runStart, attemptStart(nil, run))
	assert.Equal(t, runStart, attemptStart(task, &domain.Run{AttemptID: "zz", StartedAt: runStart}))
}

func TestStatusPage_LiveRetryAndFailedStep(t *testing.T) {
	f := newLiveFixture(t)
	f.run("run-2", "task-2", "Flaky", 3, "ship",
		done("code", "success", 0, 0), done("test", "fail", 0, 0), done("test", "success", 0, 0))
	body := f.get()

	assert.Contains(t, body, "Retry · attempt 3")
	assert.NotContains(t, body, "First attempt")
}

func TestStatusPage_LiveQueued(t *testing.T) {
	f := newLiveFixture(t)
	f.occ.Queued = []QueuedItem{
		{TaskID: "task-q", Reason: "capacity", Since: time.Now().Add(-3*time.Minute - 5*time.Second).UTC().Format(time.RFC3339)},
		{RunID: "run-r", TaskID: "task-r", Reason: "resuming", Since: time.Now().UTC().Format(time.RFC3339)},
	}
	body := f.get()

	assert.Contains(t, body, `0 of 4 slots`)
	assert.Contains(t, body, "Queued 1")
	assert.Contains(t, body, `task-q · <a class="proj-link" href="/myapp">myapp</a> · waiting 3m for a slot`)
	assert.Contains(t, body, "Queued 2")
	// Capacity-queued work has no run: Cancel releases the task; a resuming run stops.
	assert.Contains(t, body, `data-stop-url="/api/projects/myapp/tasks/task-q/release"`)
	assert.Contains(t, body, `data-stop-url="/api/runs/run-r/stop"`)
	assert.NotContains(t, body, "status-empty")
}

func TestStatusPage_LiveEmpty(t *testing.T) {
	f := newLiveFixture(t)
	body := f.get()
	assert.Contains(t, body, "0 of 4 slots")
	assert.Contains(t, body, "Review project loops")
	assert.NotContains(t, body, "data-cancel-target")
}
