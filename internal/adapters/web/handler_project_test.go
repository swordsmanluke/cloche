package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/module"
)

func getPage(t *testing.T, h *Handler, path string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Code, w.Body.String()
}

func TestProjectTabs_URLsAndCurrentMarker(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "pt-1", "develop", domain.RunStateSucceeded, "/home/user/myproj")

	for path, current := range map[string]string{
		"/myproj": "Tasks", "/myproj/task-abc": "Tasks", "/myproj/workflows": "Workflows", "/myproj/modules": "Modules",
	} {
		code, body := getPage(t, h, path)
		require.Equal(t, http.StatusOK, code, path)
		assert.Contains(t, body, `aria-current="page">`+current+` <span class="pp-count"`, path)
		assert.Equal(t, path == "/myproj/task-abc", strings.Contains(body, `id="console-app"`), path) // only a task still opens the console
		assert.Contains(t, body, `id="pp-remove"`, path)
	}
	code, _ := getPage(t, h, "/nope/workflows")
	assert.Equal(t, http.StatusNotFound, code)
}

func TestProjectPage_SystemPseudoProjectHasNoLoopTabsOrRemoval(t *testing.T) {
	h, _ := setupHandler(t)
	// "workflows" is a task id there, not a tab.
	for _, path := range []string{"/_system", "/_system/workflows"} {
		code, body := getPage(t, h, path)
		require.Equal(t, http.StatusOK, code, path)
		assert.Contains(t, body, `id="console-app"`, path)
		for _, absent := range []string{"pp-loop-form", "pp-remove", "pp-tabs"} {
			assert.NotContains(t, body, absent, path)
		}
	}
}

// The no-JavaScript form of the header's loop button.
func TestProjectLoopForm_ReturnsToTheProjectTab(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "pl-1", "develop", domain.RunStateSucceeded, "/home/user/myproj")
	post := func(form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/system/projects/myproj/loop", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// No loop control configured: the error is shown on the project page.
	w := post(url.Values{"action": {"start"}, "return": {"project"}, "tab": {"modules"}})
	assert.Equal(t, http.StatusNotImplemented, w.Code)
	assert.Contains(t, w.Body.String(), `<h1>myproj</h1>`)
	assert.Contains(t, w.Body.String(), "Loop control is not available here")

	h, err := NewHandler(store, store, loopControlOptions()...)
	require.NoError(t, err)
	for tab, want := range map[string]string{"workflows": "/myproj/workflows", "tasks": "/myproj", "//evil.example": "/myproj"} {
		w = post(url.Values{"action": {"stop"}, "return": {"project"}, "tab": {tab}})
		assert.Equal(t, http.StatusSeeOther, w.Code, tab)
		assert.Equal(t, want, w.Header().Get("Location"), tab)
	}
}

func loopControlOptions() []HandlerOption {
	return []HandlerOption{
		WithOrchestrateFunc(func(context.Context, string) (int, error) { return 0, nil }),
		WithStopLoopFunc(func(context.Context, string) error { return nil }),
		WithLoopStatusFunc(func(string) bool { return false }),
	}
}

func TestProjectModule_BoundPill(t *testing.T) {
	chips := moduleChips("p", "m", "a", "b", "c")
	for bound, want := range map[int][2]string{0: {"Not bound", "p-mute"}, 2: {"2 of 3", "p-mute"}, 3: {"All 3 bound", "p-ok"}} {
		m := projectModule{Workflows: chips, Bound: bound}
		assert.Equal(t, want, [2]string{m.BoundLabel(), m.BoundClass()}, bound)
	}
}

// writeModule writes a module directory holding the given module.toml.
func writeModule(t *testing.T, dir, manifest string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "module.toml"), []byte(manifest), 0o644))
}

// modulesProject registers an empty project directory called "myproj".
func modulesProject(t *testing.T) (*Handler, string) {
	t.Helper()
	h, store := setupHandler(t)
	dir := filepath.Join(t.TempDir(), "myproj")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	seedRunWithProject(t, store, "pm-1", "develop", domain.RunStateSucceeded, dir)
	return h, dir
}

func TestProjectModules_ListsVendoredAndLocalPathModules(t *testing.T) {
	h, dir := modulesProject(t)
	writeModule(t, filepath.Join(dir, ".cloche", "modules", "zeta"), `name = "zeta"
description = "Last by name"
exports = ["ship", "undo"]
requires = ["gh", "jq"]
credentials = ["GH_TOKEN"]
`)
	writeModule(t, filepath.Join(dir, "rules"), `name = "alpha"
description = "Local <rules>"
exports = ["lint"]
`)
	require.NoError(t, module.WriteLock(dir, []module.LockEntry{{Name: "alpha", Source: "path:rules"}}))

	rows, err := projectModules(dir, "myproj")
	require.NoError(t, err)
	assert.Equal(t, []projectModule{
		{Name: "alpha", Description: "Local <rules>", Workflows: moduleChips("myproj", "alpha", "lint")},
		{Name: "zeta", Description: "Last by name", Workflows: moduleChips("myproj", "zeta", "ship", "undo"),
			Requires: []string{"gh", "jq", "GH_TOKEN"}},
	}, rows)

	code, body := getPage(t, h, "/myproj/modules")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `Modules <span class="pp-count" id="pp-count-modules">2</span>`)
	assert.Equal(t, 2, strings.Count(body, `data-module=`))
	assert.Less(t, strings.Index(body, `data-module="alpha"`), strings.Index(body, `data-module="zeta"`))
	assert.Contains(t, body, "Local &lt;rules&gt;")
	assert.Contains(t, body, `<span role="cell" class="mono pm-requires">—</span>`)
	assert.Contains(t, body, `<span role="cell" class="mono pm-requires">gh · jq · GH_TOKEN</span>`)
	assert.Contains(t, body, `href="/myproj/workflows?module=zeta&amp;workflow=undo"`)
}

func TestProjectModules_EmptyStateOffersANextAction(t *testing.T) {
	h, _ := modulesProject(t)
	code, body := getPage(t, h, "/myproj/modules")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "This project has no modules")
	assert.Contains(t, body, "cloche module add")
	assert.NotContains(t, body, `role="table"`)
}

func TestProjectModules_LoadFailureIsExplained(t *testing.T) {
	h, dir := modulesProject(t)
	writeModule(t, filepath.Join(dir, ".cloche", "modules", "good"), `name = "good"`)
	writeModule(t, filepath.Join(dir, ".cloche", "modules", "saga"), "name = \n")

	code, body := getPage(t, h, "/myproj/modules")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "Modules could not be loaded")
	assert.Contains(t, body, filepath.Join("saga", "module.toml"))
	assert.Contains(t, body, "cloche validate")
	assert.NotContains(t, body, "This project has no modules")
	assert.NotContains(t, body, `role="table"`)
}
