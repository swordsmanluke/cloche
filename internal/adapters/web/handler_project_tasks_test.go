package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

type slowStatusRuns struct{ release chan struct{} }

func (s slowStatusRuns) StatusRuns(context.Context) StatusSnapshot {
	<-s.release
	return StatusSnapshot{}
}

type failingStatusRuns struct{}

func (failingStatusRuns) StatusRuns(context.Context) StatusSnapshot { return StatusSnapshot{} }
func (failingStatusRuns) StatusRunsErr(context.Context) (StatusSnapshot, error) {
	return StatusSnapshot{}, errors.New("daemon unreachable")
}

type fixedStatusRuns struct{ snap StatusSnapshot }

func (f fixedStatusRuns) StatusRuns(context.Context) StatusSnapshot { return f.snap }

func tasksPage(t *testing.T, h *Handler, path string) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	require.Equal(t, http.StatusOK, w.Code, path)
	return w.Body.String()
}

func TestTasksTab_LoadFailureShowsTryAgain(t *testing.T) {
	h, store := setupHandler(t)
	WithStatusRuns(failingStatusRuns{})(h)
	seedRunWithProject(t, store, "e-1", "develop", domain.RunStateSucceeded, "/home/user/myproj")

	body := tasksPage(t, h, "/myproj")
	assert.Contains(t, body, `data-state="error"`)
	assert.Contains(t, body, "Could not load tasks")
	assert.Contains(t, body, ">Try again</a>")
	assert.NotContains(t, body, `id="running-title"`)
}

func TestTasksTab_SlowLoadShowsSkeletonOfThreeRowsPerSection(t *testing.T) {
	h, store := setupHandler(t)
	release := make(chan struct{})
	defer close(release)
	WithStatusRuns(slowStatusRuns{release})(h)
	WithTasksLoadBudget(20 * time.Millisecond)(h)
	seedRunWithProject(t, store, "s-1", "develop", domain.RunStateSucceeded, "/home/user/myproj")

	body := tasksPage(t, h, "/myproj")
	assert.Contains(t, body, `data-state="loading"`)
	assert.Equal(t, 9, strings.Count(body, `class="row skeleton-row"`))
}

func TestTasksTab_EmptyOffersOpenWorkflows(t *testing.T) {
	h, store := setupHandler(t)
	WithStatusRuns(fixedStatusRuns{})(h)
	// A project is known by its runs; a pending run has not finished.
	seedRunWithProject(t, store, "m-1", "develop", domain.RunStatePending, "/home/user/myproj")

	body := tasksPage(t, h, "/myproj")
	assert.Contains(t, body, "No tasks yet")
	assert.Contains(t, body, `href="/myproj/workflows">Open Workflows</a>`)
}

func TestTasksTab_RunningEmptyReflectsLoopState(t *testing.T) {
	for _, running := range []bool{false, true} {
		h, store := setupHandler(t)
		WithStatusRuns(fixedStatusRuns{})(h)
		WithLoopStatusFunc(func(string) bool { return running })(h)
		seedRunWithProject(t, store, "r-1", "develop", domain.RunStateSucceeded, "/home/user/myproj")

		body := tasksPage(t, h, "/myproj")
		assert.Contains(t, body, "Nothing running")
		assert.Equal(t, !running, strings.Contains(body, "The loop is stopped"), "running=%v", running)
		assert.Equal(t, running, strings.Contains(body, "Waiting for tasks"), "running=%v", running)
		// The header's button reads Stop loop while running; the section's reads Start loop.
		assert.Equal(t, 2*boolInt(!running), strings.Count(body, ">Start loop</button>"), "running=%v", running)
	}
}

func TestTasksTab_RepoSubTabsFilterAndTaskIDsRedirect(t *testing.T) {
	h, store := setupHandler(t)
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "config.toml"), []byte(
		"[[repositories]]\nname = \"api\"\npath = \"api\"\n[[repositories]]\nname = \"web\"\npath = \"web\"\n"), 0o644))
	seedRunWithProject(t, store, "p-1", "develop", domain.RunStateSucceeded, dir)
	slug := filepath.Base(dir)
	WithStatusRuns(fixedStatusRuns{StatusSnapshot{Running: []StatusRunningRun{
		{RunID: "r-api", TaskID: "t-api", TaskTitle: "API task", Project: slug, Repositories: []string{"api"}, CurrentStep: "code"},
		{RunID: "r-web", TaskID: "t-web", TaskTitle: "Web task", Project: slug, Repositories: []string{"web"}, CurrentStep: "code"},
	}}})(h)

	body := tasksPage(t, h, "/"+slug+"/web")
	assert.Contains(t, body, `<a href="/`+slug+`/web" aria-current="page">web</a>`)
	assert.Contains(t, body, "Web task")
	assert.NotContains(t, body, "API task")
	assert.NotContains(t, body, "Step 1 of 1")
	assert.Contains(t, body, "<a href=\"/"+slug+"\">All</a>")
	// The label counts the whole project whichever repository is open.
	assert.Contains(t, body, `id="pp-count-tasks">2<`)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/"+slug+"/t-api", nil))
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/"+slug+"/tasks/t-api", w.Header().Get("Location"))
}

func TestTasksTab_SingleRepoHasNoSubTabs(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "q-1", "develop", domain.RunStateSucceeded, "/home/user/myproj")
	assert.NotContains(t, tasksPage(t, h, "/myproj"), "pp-repotabs")
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// rowHTML is the markup of the first row of class whose markup holds needle.
func rowHTML(t *testing.T, body, class, needle string) string {
	t.Helper()
	for _, chunk := range strings.Split(body, `<div class="row `+class)[1:] {
		if i := strings.Index(chunk, `<div class="row `); i >= 0 {
			chunk = chunk[:i]
		}
		if strings.Contains(chunk, needle) {
			return chunk
		}
	}
	require.Failf(t, "no row", "%s row with %q", class, needle)
	return ""
}

func TestTasksTab_LiveSectionsLinkTasksAndLogs(t *testing.T) {
	h, store := setupHandler(t)
	ctx := context.Background()
	const dir = "/work/alpha"
	for _, r := range []struct {
		id, task, title string
		state           domain.RunState
	}{{"run-11", "alpha-1", "Fix login", domain.RunStateRunning}, {"run-21", "alpha-2", "Add search", domain.RunStateSucceeded}, {"run-31", "alpha-3", "Migrate db", domain.RunStateFailed}} {
		run := domain.NewRun(r.id, "develop")
		run.ProjectDir, run.TaskID, run.TaskTitle, run.State, run.StartedAt = dir, r.task, r.title, r.state, time.Now().Add(-time.Hour)
		require.NoError(t, store.CreateRun(ctx, run))
	}
	h.taskStore = store
	h.attentionProvider = &mockAttentionProvider{items: map[string][]attention.Item{dir: {{
		Kind: attention.KindRepeatFailure, ProjectDir: dir, TaskID: "alpha-3", RunID: "run-31",
		Reason: "3 consecutive failed attempts", Since: time.Now().Add(-20 * time.Minute), Actions: []string{"release"}, Key: "repeat-failure:alpha-3",
	}}}}
	WithStatusRuns(fixedStatusRuns{StatusSnapshot{
		Slots: 3,
		Running: []StatusRunningRun{
			{RunID: "run-11", TaskID: "alpha-1", TaskTitle: "Fix login", Project: "alpha", Workflow: "develop", CurrentStep: "implement", Attempt: 1},
			{RunID: "adhoc-run", TaskTitle: "Ad hoc run", Project: "alpha", Workflow: "develop", CurrentStep: "implement", Attempt: 1},
		},
		Queued: []StatusQueuedRun{
			{TaskID: "alpha-7", TaskTitle: "Add export", Project: "alpha", ProjectSlug: "alpha"},
			{TaskID: "alpha-8", Project: "alpha", ProjectSlug: "alpha"},
		},
	}})(h)

	body := tasksPage(t, h, "/alpha")
	for _, section := range []string{"Needs attention", "Running", "Recent"} {
		assert.Contains(t, body, ">"+section+" <")
	}
	logs := func(task, run string) string { return `href="/alpha/tasks/` + task + `/runs/` + run + `?tab=logs"` }

	running := rowHTML(t, body, "status-row", "Fix login")
	assert.Contains(t, running, `<a class="status-title" href="/alpha/tasks/alpha-1">Fix login</a>`)
	assert.Contains(t, running, logs("alpha-1", "run-11"))
	adhoc := rowHTML(t, body, "status-row", "Ad hoc run")
	assert.NotContains(t, adhoc, "<a ", "a running run with no task id is not a link")
	assert.NotContains(t, adhoc, "/tasks/")

	attn := rowHTML(t, body, "attn-row", "alpha-3")
	assert.Contains(t, attn, `href="/alpha/tasks/alpha-3"`)
	assert.Contains(t, attn, logs("alpha-3", "run-31"))

	// Queued rows link the Task page, not the redirect-only /{project}/{task}.
	assert.Contains(t, rowHTML(t, body, "status-queued", "Add export"), `<a class="status-title" href="/alpha/tasks/alpha-7">Add export</a>`)
	assert.Contains(t, rowHTML(t, body, "status-queued", "alpha-7"), `<a class="proj-link" href="/alpha/tasks/alpha-7">alpha-7</a>`)
	assert.Contains(t, rowHTML(t, body, "status-queued", "alpha-8"), `<a class="proj-link" href="/alpha/tasks/alpha-8">alpha-8</a>`)
	for _, redirectOnly := range []string{`href="/alpha/alpha-7"`, `href="/alpha/alpha-8"`, `href="/alpha/alpha-1"`} {
		assert.NotContains(t, body, redirectOnly)
	}
}
