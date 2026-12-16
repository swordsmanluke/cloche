package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

const runErrLine = "FAIL internal/queue TestRetryBudget: expected 3 retries, got 0"

type runPageEnv struct {
	t     *testing.T
	store *sqlite.Store
	dir   string
	opts  []HandlerOption
}

func newRunPageEnv(t *testing.T) *runPageEnv {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	return &runPageEnv{t: t, store: store, dir: t.TempDir()}
}

// addRun saves a top-level run of task ck-42 with the given state. A failed
// run gets a failing "test" step whose output starts with a noise line and
// then errLine.
func (e *runPageEnv) addRun(id string, n int, state domain.RunState, errLine string) *domain.Run {
	ctx := context.Background()
	r := domain.NewRun(id, "develop")
	r.ProjectDir, r.TaskID, r.TaskTitle = e.dir, "ck-42", "Add retry budget"
	r.AttemptID = "att-" + id
	r.State = state
	r.StartedAt = t0.Add(time.Duration(n) * time.Hour)
	if state != domain.RunStateRunning {
		r.CompletedAt = r.StartedAt.Add(10 * time.Minute)
	}
	require.NoError(e.t, e.store.CreateRun(ctx, r))
	require.NoError(e.t, e.store.UpdateRun(ctx, r))
	result := "success"
	if state == domain.RunStateFailed {
		result = "fail"
	}
	if state != domain.RunStateRunning {
		require.NoError(e.t, e.store.SaveCapture(ctx, id, &domain.StepExecution{
			StepName: "test", Result: result, StartedAt: r.StartedAt, CompletedAt: r.CompletedAt,
			Usage: &domain.TokenUsage{InputTokens: 40000, OutputTokens: 21000, AgentName: "claude"},
		}))
	}
	if errLine != "" {
		out := filepath.Join(e.dir, ".cloche", id, "output")
		require.NoError(e.t, os.MkdirAll(out, 0o755))
		require.NoError(e.t, os.WriteFile(filepath.Join(out, "test.log"), []byte("=== RUN\n"+errLine+"\nexit 1\n"), 0o644))
	}
	return r
}

func (e *runPageEnv) get(path string) (int, string) {
	h, err := NewHandler(e.store, e.store, e.opts...)
	require.NoError(e.t, err)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Code, w.Body.String()
}

func (e *runPageEnv) slug() string { return filepath.Base(e.dir) }

func (e *runPageEnv) runURL(id string) string { return "/" + e.slug() + "/tasks/ck-42/runs/" + id }

func TestRunPage_FailedMultiAttemptShowsTrueFactsAndAttempts(t *testing.T) {
	e := newRunPageEnv(t)
	e.addRun("r1", 0, domain.RunStateFailed, runErrLine)
	e.addRun("r2", 1, domain.RunStateFailed, runErrLine)
	r3 := e.addRun("r3", 2, domain.RunStateFailed, runErrLine)
	r3.ContainerID, r3.ContainerKept, r3.BaseSHA = "c-83f1d2", true, "4b1c9aa0123456"
	require.NoError(t, e.store.UpdateRun(context.Background(), r3))
	require.NoError(t, e.store.SetContextKey(context.Background(), "ck-42", "att-r3", "r3", "develop:test:prompt_file", "implement.md"))
	require.NoError(t, e.store.SetContextKey(context.Background(), "ck-42", "att-r3", "r3", "develop:test:prompt_rev", "e0ad5d4"))

	code, body := e.get(e.runURL("r3"))
	require.Equal(t, http.StatusOK, code)
	for _, want := range []string{
		`aria-current="page">Attempt 3<`, "<h1>Add retry budget</h1>",
		`p-bad">Failed<`, "Stopped at develop &gt; test. The same step failed on all 3 attempts.",
		"<dd>develop</dd>", `<dd class="mono">r3</dd>`, "Nov 19, 11:00", "10m",
		"61.0k · claude", "c-83f1d2 · kept · unknown", `<dd class="mono">4b1c9aa</dd>`,
		"implement.md @ e0ad5d4", "The first error is identical on all 3 attempts.",
	} {
		assert.Contains(t, body, want)
	}
	assert.Equal(t, 3, strings.Count(body, `data-attempt="`))
	// The Steps section shows the step's full output; the first error in the
	// Attempts table comes from it, not from the noise line.
	attempts, _, _ := strings.Cut(body, `id="steps-title"`)
	assert.Equal(t, 3, strings.Count(attempts, runErrLine), "first error comes from the step output, not the noise line")
	assert.NotContains(t, attempts, "=== RUN")
	assert.Equal(t, 1, strings.Count(body, `aria-current="true"`))
	assert.Contains(t, body, `data-attempt="3" aria-current="true"`)
	assert.Contains(t, body, "unknown</span>") // attempts 1 and 2 recorded no prompt
}

func TestRunPage_SelectsAttemptByRunID(t *testing.T) {
	e := newRunPageEnv(t)
	e.addRun("r1", 0, domain.RunStateFailed, runErrLine)
	e.addRun("r2", 1, domain.RunStateFailed, "other failure")
	_, body := e.get(e.runURL("r1"))
	assert.Contains(t, body, `aria-current="page">Attempt 1<`)
	assert.Contains(t, body, `data-attempt="1" aria-current="true"`)
	assert.NotContains(t, body, "The first error is identical")
}

func TestRunPage_SuccessfulRun(t *testing.T) {
	e := newRunPageEnv(t)
	e.addRun("r1", 0, domain.RunStateSucceeded, "")
	code, body := e.get(e.runURL("r1"))
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `p-ok">Passed<`)
	assert.Contains(t, body, "This run passed on")
	assert.NotContains(t, body, "Stopped at develop")
	assert.Equal(t, 1, strings.Count(body, `data-attempt="`))
	assert.Contains(t, body, `data-attempt="1" aria-current="true"`)
}

func TestRunPage_RunningSecondAttempt(t *testing.T) {
	e := newRunPageEnv(t)
	e.addRun("r1", 0, domain.RunStateFailed, runErrLine)
	e.addRun("r2", 1, domain.RunStateRunning, "")
	code, body := e.get(e.runURL("r2"))
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `p-info">Running<`)
	assert.Contains(t, body, "still running")
	assert.Equal(t, 2, strings.Count(body, `data-attempt="`))
	assert.Contains(t, body, `data-attempt="2" aria-current="true"`)
}

func TestRunPage_MissingDataShowsUnknown(t *testing.T) {
	e := newRunPageEnv(t)
	r := e.addRun("r1", 0, domain.RunStateFailed, "")
	r.ContainerID, r.ContainerKept = "c-1", true
	require.NoError(t, e.store.UpdateRun(context.Background(), r))
	code, body := e.get(e.runURL("r1"))
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "c-1 · kept · unknown")
	assert.Contains(t, body, `<dd class="mono">unknown</dd>`) // base revision
	assert.Contains(t, body, `<span class="mono">unknown</span>`)
	assert.Contains(t, body, "Stopped at develop &gt; test.")
}

func TestRunPage_UnknownRunOrWrongTaskOrProjectIs404(t *testing.T) {
	e := newRunPageEnv(t)
	e.addRun("r1", 0, domain.RunStateFailed, runErrLine)
	for _, p := range []string{
		e.runURL("nope"),
		"/" + e.slug() + "/tasks/other/runs/r1",
		"/nosuchproject/tasks/ck-42/runs/r1",
	} {
		code, _ := e.get(p)
		assert.Equal(t, http.StatusNotFound, code, p)
	}
}

func TestFirstErrorOf(t *testing.T) {
	assert.Equal(t, "boom: error here", firstErrorOf("start\n\n  boom: error here \nlater error"))
	assert.Equal(t, "start", firstErrorOf("start\nnothing"))
	assert.Equal(t, "", firstErrorOf("\n \n"))
	assert.Len(t, []rune(firstErrorOf(strings.Repeat("x", 500))), maxFirstErrorLen+1)
}

func TestRunPageIDs(t *testing.T) {
	task, id, ok := runPageIDs("tasks/ck-42/runs/r-1")
	assert.True(t, ok)
	assert.Equal(t, "ck-42", task)
	assert.Equal(t, "r-1", id)
	for _, s := range []string{"tasks/ck-42", "tasks/ck-42/runs", "tasks//runs/r", "tasks/a/runs/b/c", "x/a/runs/b"} {
		_, _, ok := runPageIDs(s)
		assert.False(t, ok, s)
	}
}

func TestRunPage_StopOnlyWhileTheAttemptIsActive(t *testing.T) {
	for state, want := range map[domain.RunState]bool{
		domain.RunStateRunning: true, domain.RunStateWaiting: true, domain.RunStateParked: true, domain.RunStatePending: true,
		domain.RunStateFailed: false, domain.RunStateSucceeded: false, domain.RunStateCancelled: false,
	} {
		e := newRunPageEnv(t)
		e.addRun("r1", 0, state, "")
		_, body := e.get(e.runURL("r1"))
		assert.Equal(t, want, strings.Contains(body, `data-action="stop"`), "state %s", state)
		if want {
			assert.Contains(t, body, `data-stop-url="/api/runs/r1/stop"`)
			assert.Contains(t, body, `data-confirm="`+stopConfirm+` This stops Attempt 1."`)
		}
	}
}

func TestAPIStopRun_AcceptsWaitingRun(t *testing.T) {
	h, store, mgr := setupHandlerWithContainerManager(t)
	ctx := context.Background()
	run := domain.NewRun("run-stop-wait", "develop")
	run.ProjectDir, run.ContainerID, run.State = "/proj", "cid-wait", domain.RunStateWaiting
	require.NoError(t, store.CreateRun(ctx, run))
	require.NoError(t, store.UpdateRun(ctx, run))
	mgr.containers["cid-wait"], mgr.running["cid-wait"] = true, true

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/api/runs/run-stop-wait/stop", nil))
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestRunPage_AttemptsTableHasStatusColumn(t *testing.T) {
	e := newRunPageEnv(t)
	e.addRun("r1", 0, domain.RunStateFailed, runErrLine)
	_, body := e.get(e.runURL("r1"))
	assert.Contains(t, body, `<div class="row run-att run-att-head" role="presentation"><span>Attempt</span><span>Status</span><span>First error</span><span>Duration</span><span class="num">Tokens</span><span>Prompt used</span></div>`)
	assert.Contains(t, body, `p-bad">Failed</span> <span class="mono">develop &gt; test</span>`)
}

// sizedDocker counts ContainerSize calls.
type sizedDocker struct {
	mu    sync.Mutex
	calls int
	gate  chan struct{} // ContainerSize waits for it to close
}

func (d *sizedDocker) ContainerSize(context.Context, string) (int64, error) {
	<-d.gate
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	return 3 << 20, nil
}
func (d *sizedDocker) Logs(context.Context, string) (string, error) { return "", nil }
func (d *sizedDocker) Stop(context.Context, string) error           { return nil }
func (d *sizedDocker) Remove(context.Context, string) error         { return nil }
func (d *sizedDocker) Inspect(context.Context, string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{}, nil
}
func (d *sizedDocker) count() int { d.mu.Lock(); defer d.mu.Unlock(); return d.calls }

func TestRunPage_KeptContainerSizeIsStoredNotMeasuredOnView(t *testing.T) {
	e := newRunPageEnv(t)
	r := e.addRun("run-k", 1, domain.RunStateFailed, "")
	r.ContainerID, r.ContainerKept = "c-kept", true
	require.NoError(t, e.store.UpdateRun(context.Background(), r))
	docker := &sizedDocker{gate: make(chan struct{})}
	h, err := NewHandler(e.store, e.store, WithContainerManager(docker))
	require.NoError(t, err)
	t.Cleanup(h.Close)
	get := func() string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", e.runURL("run-k"), nil))
		return w.Body.String()
	}

	// The scanner is held up measuring: the page shows unknown and does not
	// measure for itself.
	assert.Contains(t, get(), "c-kept · kept · unknown")
	assert.Contains(t, get(), "c-kept · kept · unknown")

	close(docker.gate)
	require.NoError(t, h.WaitForRetainedScan(context.Background()))
	assert.Contains(t, get(), "c-kept · kept · 3.0 MB")
	assert.Contains(t, get(), "c-kept · kept · 3.0 MB")
	assert.Equal(t, 1, docker.count(), "only the scan measured")
}
