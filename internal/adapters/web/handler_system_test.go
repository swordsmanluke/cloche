package web_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func systemDaemon(t *testing.T, projects ...systemtest.Project) *systemtest.Daemon {
	t.Helper()
	d, err := systemtest.New(web.DaemonInfo{Version: "3.21.0", StartedAt: time.Now().Add(-148 * time.Hour), Addr: "localhost:8080"})
	require.NoError(t, err)
	t.Cleanup(d.Close)
	for _, p := range projects {
		require.NoError(t, d.AddProject(p))
	}
	return d
}

func getSystem(t *testing.T, d *systemtest.Daemon, target string) string {
	t.Helper()
	w := httptest.NewRecorder()
	d.Handler.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
	require.Equal(t, http.StatusOK, w.Code)
	return w.Body.String()
}

func postLoop(h http.Handler, slug, action string, json bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/system/projects/"+slug+"/loop", strings.NewReader(url.Values{"action": {action}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if json {
		req.Header.Set("Accept", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestSystemPage_LiveRows(t *testing.T) {
	d := systemDaemon(t,
		systemtest.Project{Name: "alpha", Workflows: 2, Concurrency: 3},
		systemtest.Project{Name: "beta", Tracker: "github-tasks", Workflows: 3},
	)
	require.NoError(t, d.AddRun("beta", domain.RunStateRunning))
	require.NoError(t, d.AddRun("beta", domain.RunStateParked))

	body := getSystem(t, d, "/system?idle=1")
	assert.Contains(t, body, "v3.21.0 · up 6d 4h · dashboard on localhost:8080")
	assert.Contains(t, body, `id="sys-count">2<`)
	assert.Contains(t, body, "1 running · 1 parked")
	assert.Contains(t, body, "1 of 1")
	assert.Contains(t, body, "0 of 3")
	assert.Contains(t, body, ">beads<")
	assert.Contains(t, body, ">GitHub Issues<")
	assert.Contains(t, body, `class="num">2<`)
	assert.Contains(t, body, `class="num">3<`)
	assert.Contains(t, body, `aria-label="Start loop for alpha"`)
	assert.Contains(t, body, "Hide 1 idle projects")
	assert.Less(t, strings.Index(body, `data-slug="beta"`), strings.Index(body, `data-slug="alpha"`), "working projects first")
}

func TestSystemPage_NoProjects(t *testing.T) {
	body := getSystem(t, systemDaemon(t), "/system")
	assert.Contains(t, body, "No projects yet.")
	assert.Contains(t, body, "<code>cloche init</code>")
	assert.NotContains(t, body, `role="table"`)
}

func TestSystemPage_StoreErrorOffersNextAction(t *testing.T) {
	d := systemDaemon(t)
	require.NoError(t, d.Store.Close())

	w := httptest.NewRecorder()
	d.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/system", nil))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "Could not read the projects")
	assert.Contains(t, w.Body.String(), "cloche doctor")
	assert.NotContains(t, w.Body.String(), "No projects yet.")
}

func TestSystemLoopToggle_StopsOnlyNewPickups(t *testing.T) {
	d := systemDaemon(t, systemtest.Project{Name: "alpha", Concurrency: 1, Tasks: []string{"a-1", "a-2"}})
	require.NoError(t, d.StartLoop("alpha"))
	require.NoError(t, d.WaitAttempt("a-1", domain.AttemptResultRunning))
	require.NoError(t, systemtest.Wait("a-2 to queue", func() (bool, error) {
		return strings.Contains(getSystem(t, d, "/system"), "1 running · 1 queued"), nil
	}))

	w := postLoop(d.Handler, "alpha", "stop", true)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"running":false`)
	assert.Contains(t, w.Body.String(), `"rightNow":"1 running"`)
	assert.False(t, d.Server.LoopRunning(d.Dir("alpha")))

	require.NoError(t, d.Release("alpha"))
	require.NoError(t, d.WaitAttempt("a-1", domain.AttemptResultSucceeded))
	time.Sleep(300 * time.Millisecond)
	picked, err := d.Attempted("a-2")
	require.NoError(t, err)
	assert.False(t, picked, "a stopped loop picks up nothing")

	w = postLoop(d.Handler, "alpha", "start", false)
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/system", w.Header().Get("Location"))
	require.NoError(t, systemtest.Wait("a-2 to be picked up", func() (bool, error) { return d.Attempted("a-2") }))
}

func TestSystemLoopToggle_Errors(t *testing.T) {
	d := systemDaemon(t, systemtest.Project{Name: "alpha"})
	assert.Equal(t, http.StatusNotFound, postLoop(d.Handler, "nope", "stop", true).Code)
	assert.Equal(t, http.StatusBadRequest, postLoop(d.Handler, "alpha", "pause", true).Code)

	// The daemon refuses a loop nested inside one that is already running.
	require.NoError(t, d.AddProject(systemtest.Project{Name: "alpha/inner"}))
	require.NoError(t, d.StartLoop("alpha"))
	for _, json := range []bool{true, false} {
		w := postLoop(d.Handler, "inner", "start", json)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "Could not start the loop for inner")
		assert.Contains(t, w.Body.String(), "to retry")
	}
}

func TestSystemLoopToggle_WithoutLoopControl(t *testing.T) {
	d := systemDaemon(t, systemtest.Project{Name: "alpha"})
	h, err := web.NewHandler(d.Store, d.Store)
	require.NoError(t, err)
	w := postLoop(h, "alpha", "stop", false)
	assert.Equal(t, http.StatusNotImplemented, w.Code)
	assert.Contains(t, w.Body.String(), "cloche loop stop")
}
