package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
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
		"/myproj": "Tasks", "/myproj/workflows": "Workflows", "/myproj/modules": "Modules",
	} {
		code, body := getPage(t, h, path)
		require.Equal(t, http.StatusOK, code, path)
		assert.Contains(t, body, `aria-current="page">`+current+` <span class="pp-count"`, path)
		assert.Contains(t, body, `id="pp-remove"`, path)
	}
	code, _ := getPage(t, h, "/nope/workflows")
	assert.Equal(t, http.StatusNotFound, code)
}

func TestProjectPage_SystemPseudoProjectHasNoTasksTab(t *testing.T) {
	h, _ := setupHandler(t)
	for _, path := range []string{"/_system", "/_system/workflows"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		assert.Equal(t, http.StatusFound, w.Code, path)
		assert.Equal(t, "/system", w.Header().Get("Location"), path)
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

// liveOccupancy answers every project's loop snapshot from fn, which may change.
type liveOccupancy func() LoopOccupancy

func (o liveOccupancy) LoopOccupancySnapshot(string) (LoopOccupancy, bool) { return o(), true }
func (o liveOccupancy) AllLoopOccupancy() []ProjectOccupancy               { return nil }

// The project page's concurrency controls: the page shows the running loop's
// slots with a decrease and an increase form, and a press changes the loop at
// once without writing .cloche/config.toml.
func TestProjectConcurrencyControls(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	dir := filepath.Join(t.TempDir(), "myproj")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	cfgPath := filepath.Join(dir, ".cloche", "config.toml")
	cfg := "[orchestration]\nconcurrency = 3\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfg), 0o644))
	seedRunWithProject(t, store, "pc-1", "develop", domain.RunStateSucceeded, dir)

	slots := 3
	var set []int
	occ := liveOccupancy(func() LoopOccupancy { return LoopOccupancy{MaxConcurrency: slots} })
	h, err := NewHandler(store, store, WithOccupancyProvider(occ), WithLoopStatusFunc(func(string) bool { return true }),
		WithConcurrencyFunc(func(_ context.Context, d string, n int) error {
			assert.Equal(t, dir, d)
			set, slots = append(set, n), n
			return nil
		}))
	require.NoError(t, err)
	press := func(action string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/system/projects/myproj/concurrency", strings.NewReader(url.Values{"action": {action}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	_, body := getPage(t, h, "/myproj")
	assert.Regexp(t, `id="pp-concurrency-value"[^>]*>3<`, body)
	assert.Contains(t, body, `id="pp-concurrency-increase"`)
	assert.Contains(t, body, `id="pp-concurrency-decrease"`)

	w := press("increase")
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/myproj", w.Header().Get("Location"))
	_, body = getPage(t, h, "/myproj")
	assert.Regexp(t, `id="pp-concurrency-value"[^>]*>4<`, body)

	assert.Equal(t, http.StatusSeeOther, press("decrease").Code)
	assert.Equal(t, []int{4, 3}, set)

	// At the minimum a press is answered with a note and changes nothing.
	slots = 1
	w = press("decrease")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "Minimum reached: concurrency stays at 1.")
	assert.Equal(t, []int{4, 3}, set)

	got, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, cfg, string(got))
}

func TestProjectPage_UnderSharedHeaderAndNamedAfterAPage(t *testing.T) {
	for _, c := range []struct{ name, slug, page string }{
		{"rocket", "rocket", ""},
		{"trends", "acme--trends", "Trends"},
		{"system", "acme--system", "System"},
		{"_system", "acme--_system", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, store := setupHandler(t)
			seedRunWithProject(t, store, "run-"+c.name, "develop", domain.RunStateSucceeded, "/work/acme/"+c.name)
			// Activity in the System pseudo-project, which has no projectless dir of its own.
			sys := domain.NewRun("run-sys", "develop")
			require.NoError(t, store.CreateRun(context.Background(), sys))

			code, body := getPage(t, h, "/"+c.slug)
			require.Equal(t, http.StatusOK, code)
			assert.Contains(t, body, "<title>"+c.name)
			assert.Contains(t, body, `aria-current="page">Tasks <`)
			assert.Contains(t, body, `<a href="/`+c.slug+`"`)
			assert.Less(t, strings.Index(body, `class="rd-header"`), strings.Index(body, `class="pp-tabs"`), "the console sits under the shared header")
			assert.Contains(t, body, `href="/static/style.css"`)

			switch c.page {
			case "":
				if c.name == "_system" {
					w := httptest.NewRecorder()
					h.ServeHTTP(w, httptest.NewRequest("GET", "/_system", nil))
					assert.Equal(t, http.StatusFound, w.Code)
					assert.Equal(t, "/system", w.Header().Get("Location"), "the pseudo-project still leads to the System page")
				}
			default:
				code, body = getPage(t, h, "/"+c.name)
				require.Equal(t, http.StatusOK, code)
				assert.Contains(t, body, "<h1>"+c.page+"</h1>", "the bare address is still the new page")
			}
		})
	}
}

// buildCacheProject is a project directory with one workflow, known to the
// store by a finished run, behind a handler whose workflow builds go through hook.
func buildCacheProject(t *testing.T, hook func(string) error) (*Handler, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "wfcacheproj")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	wf := "workflow develop {\n  step start { run = \"true\"\n    results = [success, fail] }\n  step finish { run = \"true\"\n    results = [success, fail] }\n" +
		"  start:success -> finish\n  start:fail -> abort\n  finish:success -> done\n  finish:fail -> abort\n}\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "develop.cloche"), []byte(wf), 0o644))
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	seedRunWithProject(t, store, "run-old", "develop", domain.RunStateSucceeded, dir)
	h, err := NewHandler(store, store, WithWorkflowBuildHook(hook))
	require.NoError(t, err)
	return h, "/wfcacheproj/workflows"
}

// waitBuildOver polls the status endpoint the page's own script polls.
func waitBuildOver(t *testing.T, h *Handler, want string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, body := getPage(t, h, "/api/projects/wfcacheproj/workflows/status")
		return strings.Contains(body, `"`+want+`"`)
	}, 5*time.Second, 20*time.Millisecond)
}

func TestWorkflowsTab_BuildLifecycleAndCache(t *testing.T) {
	var builds atomic.Int32
	gate := make(chan struct{})
	h, tab := buildCacheProject(t, func(string) error { builds.Add(1); <-gate; return nil })

	// The first load answers while the build is held, with a spinner.
	code, body := getPage(t, h, tab)
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "Building workflows...")
	assert.Contains(t, body, `class="pw-spinner"`)
	waitBuildOver(t, h, "building")
	require.Eventually(t, func() bool { return builds.Load() == 1 }, 5*time.Second, 5*time.Millisecond)

	// When the build finishes the workflows replace the spinner.
	close(gate)
	waitBuildOver(t, h, "built")
	_, body = getPage(t, h, tab)
	assert.NotContains(t, body, "Building workflows...")
	assert.NotContains(t, body, `class="pw-spinner"`)
	for _, want := range []string{`id="pw-graph"`, "develop", "start", "finish"} {
		assert.Contains(t, body, want)
	}

	// Unchanged files reuse the cache: no spinner and no second build.
	_, body = getPage(t, h, tab)
	assert.NotContains(t, body, "Building workflows...")
	assert.Contains(t, body, `id="pw-data"`)
	assert.EqualValues(t, 1, builds.Load())
}

func TestWorkflowsTab_FailedBuildNamesTheProblem(t *testing.T) {
	h, tab := buildCacheProject(t, func(string) error { return errors.New("the workflow store is unreadable") })
	getPage(t, h, tab)
	waitBuildOver(t, h, "failed")

	_, body := getPage(t, h, tab)
	assert.NotContains(t, body, "Building workflows...")
	assert.Contains(t, body, "could not be built")
	assert.Contains(t, body, "the workflow store is unreadable")
	assert.NotContains(t, body, `id="pw-graph"`)
}
