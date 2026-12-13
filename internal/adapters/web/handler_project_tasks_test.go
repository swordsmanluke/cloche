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

// A Running row's title links to the Task page, on the Status page and on the
// project's Tasks tab alike.
func TestRunningRowTitleLinksToTaskPage(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "a-1", "develop", domain.RunStateSucceeded, "/work/alpha")
	WithStatusRuns(fixedStatusRuns{StatusSnapshot{Slots: 3, Running: []StatusRunningRun{
		{RunID: "alpha-1-run", TaskID: "alpha-1", TaskTitle: "Fix login", Project: "alpha", Workflow: "develop", CurrentStep: "implement"},
	}}})(h)

	for _, path := range []string{"/", "/alpha"} {
		assert.Contains(t, tasksPage(t, h, path), `<a class="status-title" href="/alpha/tasks/alpha-1">Fix login</a>`, path)
	}
}
