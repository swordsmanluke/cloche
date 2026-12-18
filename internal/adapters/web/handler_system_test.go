package web_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	assert.Contains(t, body, "<h1>System</h1>")
	assert.Contains(t, body, ">Daemon running</span>")
	assert.Contains(t, body, ">v3.21.0 · up 6d 4h · dashboard on localhost:8080</span>")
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
	assert.NotContains(t, body, `id="sys-table"`)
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

// brokenContainers fails every call.
type brokenContainers struct{}

var errNoDocker = errors.New("docker is down")

func (brokenContainers) RetainedContainers(context.Context) ([]web.RetainedContainer, error) {
	return nil, errNoDocker
}
func (brokenContainers) DeleteRetainedContainer(context.Context, string) (web.DeleteOutcome, error) {
	return web.DeleteOutcome{}, errNoDocker
}
func (brokenContainers) DeleteProjectContainers(context.Context, string) (web.DeleteOutcome, error) {
	return web.DeleteOutcome{}, errNoDocker
}

func serve(h http.Handler, method, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, target, nil))
	return w
}

// retainedHandler serves d's store with docker behind it.
func retainedHandler(t *testing.T, d *systemtest.Daemon, docker *systemtest.Docker) *web.Handler {
	t.Helper()
	h, err := web.NewHandler(d.Store, d.Store, web.WithContainerManager(docker))
	require.NoError(t, err)
	h.RescanRetained(context.Background())
	return h
}

func seedKept(t *testing.T, d *systemtest.Daemon, docker *systemtest.Docker, run systemtest.Run) {
	t.Helper()
	docker.Add(run.Container)
	if run.State == "" {
		run.State = domain.RunStateFailed
	}
	if run.ProjectDir == "" {
		run.ProjectDir = "/work/cloche"
	}
	run.Kept = true
	require.NoError(t, systemtest.SeedRun(context.Background(), d.Store, run))
}

func TestSystemDeleteContainers_ReplyWithRedrawnSection(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	require.NoError(t, systemtest.SeedSamples(context.Background(), d.Store, docker, systemtest.Samples()))
	h := retainedHandler(t, d, docker)

	w := serve(h, "DELETE", "/system/containers/cl-usjb-a3")
	require.Equal(t, http.StatusOK, w.Code)
	assert.True(t, strings.HasPrefix(strings.TrimSpace(w.Body.String()), `<section class="panel" id="retained"`), "only the section")
	assert.NotContains(t, w.Body.String(), "cl-usjb-a3")
	assert.Equal(t, "Retained containers 13", pageText(regexp.MustCompile(`(?s)<h2.*?</h2>`).FindString(w.Body.String())))
	assert.Contains(t, w.Body.String(), ">Show 9 more</button>")

	w = serve(h, "DELETE", "/system/projects/weave/containers?more=1")
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "weave")
	assert.Contains(t, w.Body.String(), ">Show fewer</button>")
	assert.NotContains(t, w.Body.String(), " hidden>\n            <span", "an open list stays open")
}

func TestSystemRetainedContainers_OneRowPerContainerNoneInUse(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	now := time.Now()
	full := strings.Repeat("ab12", 16)
	seedKept(t, d, docker, systemtest.Run{ID: "old", Container: full, State: domain.RunStateFailed, Ended: now.Add(-time.Hour)})
	seedKept(t, d, docker, systemtest.Run{ID: "new", Container: full, State: domain.RunStateCancelled, Ended: now})
	// A container a parked or running run also refers to is not offered.
	for _, state := range []domain.RunState{domain.RunStateParked, domain.RunStateRunning} {
		id := "shared-" + string(state)
		seedKept(t, d, docker, systemtest.Run{ID: "done-" + id, Container: id, Ended: now})
		seedKept(t, d, docker, systemtest.Run{ID: "live-" + id, Container: id, State: state, Ended: now})
	}
	h := retainedHandler(t, d, docker)

	body := serve(h, "GET", "/system").Body.String()
	assert.Equal(t, "Retained containers 1", pageText(regexp.MustCompile(`(?s)<h2.*?</h2>`).FindString(panel(t, body, "retained"))))
	assert.Contains(t, body, `data-container="`+full+`"`)
	assert.Contains(t, body, "Delete container "+full[:12]+"?", "named as docker ps does")
	assert.Contains(t, body, ">new</span>")
	assert.NotContains(t, body, "shared-")

	require.Equal(t, http.StatusOK, serve(h, "DELETE", "/system/projects/cloche/containers").Code)
	assert.Equal(t, []string{full}, docker.Removed())
	for _, id := range []string{"old", "new"} {
		run, err := d.Store.GetRun(context.Background(), id)
		require.NoError(t, err)
		assert.False(t, run.ContainerKept, id)
	}
}

func TestSystemRetainedContainers_DockerNotAnswering(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	seedKept(t, d, docker, systemtest.Run{ID: "r1", Container: "c1", Ended: time.Now()})
	docker.InspectErr["c1"] = errNoDocker
	h := retainedHandler(t, d, docker)

	body := serve(h, "GET", "/system").Body.String()
	assert.NotContains(t, body, "could not report every size")

	// Not answering is not the same as gone: the row stays.
	w := serve(h, "DELETE", "/system/containers/c1")
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "docker is down")
	run, err := d.Store.GetRun(context.Background(), "r1")
	require.NoError(t, err)
	assert.True(t, run.ContainerKept)
}

func TestSystemDeleteProjectContainers_PartialFailureRedrawsWhatIsLeft(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	seedKept(t, d, docker, systemtest.Run{ID: "r1", Container: "goes", Ended: time.Now()})
	seedKept(t, d, docker, systemtest.Run{ID: "r2", Container: "stays", Ended: time.Now()})
	docker.RemoveErr["stays"] = errors.New("device busy")
	h := retainedHandler(t, d, docker)

	w := serve(h, "DELETE", "/system/projects/cloche/containers")
	require.Equal(t, http.StatusInternalServerError, w.Code)
	var reply struct{ Error, Section string }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reply))
	assert.Contains(t, reply.Error, "device busy")
	assert.Contains(t, reply.Section, `data-container="stays"`)
	assert.NotContains(t, reply.Section, `data-container="goes"`)
}

// heldScans is a retained container source whose next scan can be held back
// after it has taken its snapshot of the containers, as a slow Docker would.
type heldScans struct {
	mu      sync.Mutex
	list    []web.RetainedContainer
	gate    chan struct{} // the next scan waits for it to close
	started chan struct{} // closed when a gated scan has taken its snapshot
}

func (s *heldScans) RetainedContainers(ctx context.Context) ([]web.RetainedContainer, error) {
	s.mu.Lock()
	snap, gate, started := append([]web.RetainedContainer(nil), s.list...), s.gate, s.started
	s.gate = nil
	s.mu.Unlock()
	if gate != nil {
		close(started)
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return snap, nil
}

func (s *heldScans) DeleteRetainedContainer(_ context.Context, id string) (web.DeleteOutcome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, c := range s.list {
		if c.ContainerID == id {
			s.list = append(s.list[:i:i], s.list[i+1:]...)
			break
		}
	}
	return web.DeleteOutcome{Removed: 1}, nil
}
func (s *heldScans) DeleteProjectContainers(context.Context, string) (web.DeleteOutcome, error) {
	return web.DeleteOutcome{}, nil
}

// hold makes the next scan wait; it returns what releases it and what says it began.
func (s *heldScans) hold() (release func(), started <-chan struct{}) {
	gate, st := make(chan struct{}), make(chan struct{})
	s.mu.Lock()
	s.gate, s.started = gate, st
	s.mu.Unlock()
	return func() { close(gate) }, st
}

func retainedPair(t *testing.T) (*heldScans, *web.Handler) {
	t.Helper()
	d := systemDaemon(t)
	src := &heldScans{list: []web.RetainedContainer{
		{ContainerID: "cont-alpha", Project: "alpha", KeptBecause: "failed"},
		{ContainerID: "cont-beta", Project: "beta", KeptBecause: "failed"}}}
	h, err := web.NewHandler(d.Store, d.Store, web.WithRetainedContainerSource(src))
	require.NoError(t, err)
	t.Cleanup(h.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, h.WaitForRetainedScan(ctx))
	return src, h
}

func retainedPage(h http.Handler) string {
	body := serve(h, "GET", "/system").Body.String()
	return regexp.MustCompile(`(?s)<section class="panel" id="retained".*?</section>`).FindString(body)
}

// A scan that started before a delete and ends after the delete's rescan must
// not bring the deleted container back.
func TestSystemRetainedContainers_SlowScanBeforeADeleteDoesNotRestoreIt(t *testing.T) {
	src, h := retainedPair(t)
	release, started := src.hold()
	slow := make(chan struct{})
	go func() { h.RescanRetained(context.Background()); close(slow) }()
	<-started

	require.Equal(t, http.StatusOK, serve(h, "DELETE", "/system/containers/cont-alpha").Code)
	release()
	<-slow

	section := retainedPage(h)
	assert.Contains(t, section, `data-container="cont-beta"`)
	assert.NotContains(t, section, `data-container="cont-alpha"`)
}

// The scan a delete starts runs to the end and is stored even if the browser
// goes away while it is running.
func TestSystemRetainedContainers_DeleteRescanOutlivesTheRequest(t *testing.T) {
	src, h := retainedPair(t)
	release, started := src.hold()
	ctx, cancel := context.WithCancel(context.Background())
	answered := make(chan struct{})
	go func() {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("DELETE", "/system/containers/cont-alpha", nil).WithContext(ctx))
		close(answered)
	}()
	<-started
	cancel() // the browser disconnects mid-rescan
	<-answered
	release()

	require.Eventually(t, func() bool { return !strings.Contains(retainedPage(h), `data-container="cont-alpha"`) }, 5*time.Second, 10*time.Millisecond)
	assert.Contains(t, retainedPage(h), `data-container="cont-beta"`)
}

func TestSystemRetainedContainers_Failures(t *testing.T) {
	d := systemDaemon(t)
	h, err := web.NewHandler(d.Store, d.Store, web.WithRetainedContainerSource(brokenContainers{}))
	require.NoError(t, err)
	h.RescanRetained(context.Background())

	body := serve(h, "GET", "/system").Body.String()
	assert.Contains(t, body, "Could not read the retained containers: docker is down")
	assert.Contains(t, body, "cloche doctor")
	assert.Contains(t, body, `id="host"`, "the rest of the page stays")

	for target, what := range map[string]string{
		"/system/containers/c1":              "container c1",
		"/system/projects/cloche/containers": "the containers of cloche",
	} {
		w := serve(h, "DELETE", target)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "Could not delete "+what+": docker is down")
		assert.Contains(t, w.Body.String(), "try again")
	}
}

// A project opens from the System page's Projects table and from its tasks'
// breadcrumb, and its page has the project header without a project picker.
func TestProjectPage_OpensFromSystemAndTaskBreadcrumbWithHeader(t *testing.T) {
	d := systemDaemon(t, systemtest.Project{Name: "cloche", Tasks: []string{"cl-1"}})
	require.NoError(t, d.StartLoop("cloche"))
	ctx, end := context.Background(), time.Now().Add(-time.Minute)
	require.NoError(t, d.Store.SaveTask(ctx, &domain.Task{ID: "cl-1", Title: "Add pages", Source: domain.TaskSourceExternal, ProjectDir: d.Dir("cloche"), CreatedAt: end}))
	require.NoError(t, d.Store.SaveAttempt(ctx, &domain.Attempt{ID: "att-1", TaskID: "cl-1", StartedAt: end.Add(-time.Minute), Result: domain.AttemptResultSucceeded}))
	run := domain.NewRun("run-1", "develop")
	run.ProjectDir, run.TaskID, run.AttemptID, run.State, run.StartedAt, run.CompletedAt = d.Dir("cloche"), "cl-1", "att-1", domain.RunStateSucceeded, end.Add(-time.Minute), end
	require.NoError(t, d.Store.CreateRun(ctx, run))
	get := func(target string) string {
		w := httptest.NewRecorder()
		d.Handler.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
		require.Equal(t, http.StatusOK, w.Code, target)
		return w.Body.String()
	}

	assert.Contains(t, get("/system?idle=1"), `<a class="proj-link" href="/cloche"><b>cloche</b></a>`)
	assert.Contains(t, get("/cloche/tasks/cl-1"), `<a href="/cloche">cloche</a>`)

	page := get("/cloche")
	crumbs := regexp.MustCompile(`(?s)<nav class="crumbs"[^>]*>(.*?)</nav>`).FindStringSubmatch(page)
	require.NotNil(t, crumbs)
	assert.Equal(t, "System / cloche", strings.Join(strings.Fields(regexp.MustCompile(`<[^>]+>`).ReplaceAllString(crumbs[1], " ")), " "))
	assert.Contains(t, page, "<h1>cloche</h1>")
	assert.Contains(t, page, `id="pp-loop-pill"`)
	assert.Contains(t, page, `id="pp-loop-button"`)
	assert.Contains(t, page, `class="mono pp-dir">`+d.Dir("cloche")+`<`)
	assert.NotContains(t, page, "<select")
}

var (
	htmlTags     = regexp.MustCompile(`<[^>]*>`)
	retainedRows = regexp.MustCompile(`data-container="([^"]+)"( hidden)?>`)
)

// pageText is markup as read: no tags, single spaces.
func pageText(markup string) string {
	return strings.Join(strings.Fields(html.UnescapeString(htmlTags.ReplaceAllString(markup, " "))), " ")
}

// panel is the markup of the page section with the given id.
func panel(t *testing.T, page, id string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<section class="panel" id="` + id + `".*?</section>`).FindString(page)
	require.NotEmpty(t, m, "no %q section", id)
	return m
}

func TestSystemRetainedSection_SummaryColumnsAndShowMore(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	samples := systemtest.Samples()
	require.NoError(t, systemtest.SeedSamples(context.Background(), d.Store, docker, samples))
	h := retainedHandler(t, d, docker)

	section := panel(t, serve(h, "GET", "/system").Body.String(), "retained")
	assert.Equal(t, "Retained containers 14", pageText(regexp.MustCompile(`(?s)<h2.*?</h2>`).FindString(section)))
	var cols []string
	for _, m := range regexp.MustCompile(`role="columnheader"[^>]*>([^<]+)<`).FindAllStringSubmatch(section, -1) {
		cols = append(cols, m[1])
	}
	assert.Equal(t, []string{"Task", "Run", "Kept because", "Age"}, cols)
	assert.Contains(t, section, `role="columnheader" aria-label="Action"`)
	assert.Equal(t, 14, strings.Count(section, ">Delete…</button>"))
	assert.Contains(t, section, ">Show 10 more</button>")

	// Oldest first; the first four are shown, the rest hidden.
	var shown, all []string
	for _, m := range retainedRows.FindAllStringSubmatch(section, -1) {
		all = append(all, m[1])
		if m[2] == "" {
			shown = append(shown, m[1])
		}
	}
	// Samples run in the order they were seeded, so a stable sort by days
	// keeps the older of two from the same day first.
	oldest := slices.Clone(samples)
	slices.SortStableFunc(oldest, func(a, b systemtest.Sample) int { return b.Days - a.Days })
	var want []string
	for _, c := range oldest {
		want = append(want, c.Container)
	}
	assert.Equal(t, want, all, "every container is in the markup, oldest first")
	assert.Equal(t, want[:4], shown)
}

func TestSystemRetainedSection_NothingRetained(t *testing.T) {
	d := systemDaemon(t)
	h := retainedHandler(t, d, systemtest.NewDocker())

	body := serve(h, "GET", "/system").Body.String()
	section := panel(t, body, "retained")
	assert.Contains(t, section, "No containers are retained.")
	assert.Contains(t, section, `<a href="/">Check recent runs on Status</a>`)
	assert.NotContains(t, body, "data-delete-all")
	assert.NotContains(t, body, "Delete all for")
}

func TestSystemRetainedSection_ContainerAlreadyGone(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	seedKept(t, d, docker, systemtest.Run{ID: "run-vanished", Container: "vanished", Ended: time.Now()})
	require.NoError(t, docker.Remove(context.Background(), "vanished"))
	h := retainedHandler(t, d, docker)

	assert.Equal(t, http.StatusOK, serve(h, "DELETE", "/system/containers/vanished").Code)
	h.RescanRetained(context.Background())
	run, err := d.Store.GetRun(context.Background(), "run-vanished")
	require.NoError(t, err)
	assert.False(t, run.ContainerKept, "the run is no longer flagged, not only hidden")
	assert.Contains(t, panel(t, serve(h, "GET", "/system").Body.String(), "retained"), "No containers are retained.")
}

func TestSystemHostPanel_DiskCPUMemoryLoad(t *testing.T) {
	var gib int64 = 1 << 30
	d := systemDaemon(t)
	res := web.HostResources{
		DiskUsedBytes: 466 * gib, DiskTotalBytes: 512 * gib, DiskPercent: 91,
		RunLogsBytes: int64(9.2 * float64(gib)), DatabaseBytes: 2 * gib,
		CPUPercent: 34, MemoryUsedBytes: int64(19.5 * float64(gib)), MemoryTotalBytes: 32 * gib,
		Load1: 2.4, Load5: 2.1, Load15: 1.9,
	}
	h, err := web.NewHandler(d.Store, d.Store,
		web.WithHostResourcesSource(web.NewFakeHostResources(res, nil)),
		web.WithEngineStatusConfig(web.EngineStatusConfig{DiskAlertPercent: 90}))
	require.NoError(t, err)

	host := panel(t, serve(h, "GET", "/system").Body.String(), "host")
	for _, want := range []string{
		">466 of 512 GB · 91%</span>",
		`<span class="pill p-warn">above 90% alert</span>`,
		`role="img" aria-label="Disk 91% used, above the alert threshold"`,
		`<div class="host-breakdown">Run logs 9.2 GB · cloche.db 2.0 GB</div>`,
		">34%</dd>", ">19.5 of 32 GB · 61%</dd>", ">2.4 · 2.1 · 1.9</span>",
		`href="/trends#host">30-day history</a>`,
	} {
		assert.Contains(t, host, want)
	}
}

func TestSystemHostPanel_UnreadableKeepsTheRestOfThePage(t *testing.T) {
	d := systemDaemon(t)
	h, err := web.NewHandler(d.Store, d.Store,
		web.WithContainerManager(systemtest.NewDocker()),
		web.WithHostResourcesSource(web.NewFakeHostResources(web.HostResources{}, errors.New("statfs: permission denied"))))
	require.NoError(t, err)
	h.RescanRetained(context.Background())

	body := serve(h, "GET", "/system").Body.String()
	host := panel(t, body, "host")
	assert.Contains(t, host, "Could not read the host figures")
	assert.Contains(t, host, "<code>cloche doctor</code>")
	assert.Contains(t, host, ">reload this page</a>")
	assert.Contains(t, body, `id="sys-projects-h"`)
	assert.NotContains(t, panel(t, body, "retained"), "Could not read")
}

// countingScan is a retained container source that counts its scans and can be
// held up until release is closed.
type countingScan struct {
	list    []web.RetainedContainer
	release chan struct{} // nil = answer at once
	started atomic.Int32
}

func (s *countingScan) RetainedContainers(ctx context.Context) ([]web.RetainedContainer, error) {
	s.started.Add(1)
	if s.release != nil {
		select {
		case <-s.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.list, nil
}
func (*countingScan) DeleteRetainedContainer(context.Context, string) (web.DeleteOutcome, error) {
	return web.DeleteOutcome{}, nil
}
func (*countingScan) DeleteProjectContainers(context.Context, string) (web.DeleteOutcome, error) {
	return web.DeleteOutcome{}, nil
}

func TestSystemPage_RetainedScanRunsInTheBackground(t *testing.T) {
	two := []web.RetainedContainer{
		{ContainerID: "cont-alpha-1", Project: "alpha", TaskID: "t-1", RunID: "r-1", KeptBecause: "failed"},
		{ContainerID: "cont-beta-2", Project: "beta", TaskID: "t-2", RunID: "r-2", KeptBecause: "cancelled"},
	}
	for _, tc := range []struct {
		name    string
		list    []web.RetainedContainer
		slow    bool // the first scan never finishes
		rescan  bool // a second, held up scan runs when the page loads
		loading bool
		listed  []string
		empty   bool
	}{
		{name: "first scan still running", slow: true, loading: true},
		{name: "scan found containers", list: two, listed: []string{"cont-alpha-1", "cont-beta-2"}},
		{name: "scan found none", empty: true},
		{name: "latest result stays while a new scan runs", list: two, rescan: true, listed: []string{"cont-alpha-1", "cont-beta-2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := systemDaemon(t)
			src := &countingScan{list: tc.list, release: make(chan struct{})}
			if !tc.slow {
				close(src.release)
			}
			h, err := web.NewHandler(d.Store, d.Store, web.WithRetainedContainerSource(src))
			require.NoError(t, err)
			t.Cleanup(h.Close)
			if tc.slow {
				t.Cleanup(func() { close(src.release) })
				require.NoError(t, systemtest.Wait("the first scan to begin", func() (bool, error) { return src.started.Load() == 1, nil }))
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				require.NoError(t, h.WaitForRetainedScan(ctx))
			}
			if tc.rescan {
				src.release = make(chan struct{})
				t.Cleanup(func() { close(src.release) })
				go h.RescanRetained(context.Background())
				require.NoError(t, systemtest.Wait("the second scan to begin", func() (bool, error) { return src.started.Load() == 2, nil }))
			}

			// A page that waited for the held-up scan would never answer.
			scans := src.started.Load()
			served := make(chan string, 1)
			go func() { served <- serve(h, "GET", "/system").Body.String() }()
			var body string
			select {
			case body = <-served:
			case <-time.After(5 * time.Second):
				t.Fatal("the page waited for the scan")
			}
			assert.Equal(t, scans, src.started.Load(), "rendering started no scan of its own")

			section := pageText(panel(t, body, "retained"))
			assert.Equal(t, tc.loading, strings.Contains(section, "Loading..."))
			assert.Equal(t, tc.empty, strings.Contains(section, "No containers are retained."))
			for _, id := range tc.listed {
				assert.Contains(t, panel(t, body, "retained"), `data-container="`+id+`"`)
			}
		})
	}
}

// cleanupInputs reads the three cleanup settings out of the System page.
func cleanupInputs(t *testing.T, page string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, name := range []string{"keep_days", "disk_percent", "full_disk_hours"} {
		m := regexp.MustCompile(`<input[^>]*name="` + name + `"[^>]*value="(\d+)"`).FindStringSubmatch(page)
		require.NotNil(t, m, "the System page has no %s setting", name)
		got[name] = m[1]
	}
	return got
}

func TestSystemCleanupSettings_DefaultsThenSavedAndShownAfterReload(t *testing.T) {
	d := systemDaemon(t)
	h, err := web.NewHandler(d.Store, d.Store, web.WithCleanupSettings(d.Store))
	require.NoError(t, err)
	t.Cleanup(h.Close)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	page := func() map[string]string {
		resp, err := http.Get(srv.URL + "/system")
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		b, _ := io.ReadAll(resp.Body)
		return cleanupInputs(t, string(b))
	}

	assert.Equal(t, map[string]string{"keep_days": "7", "disk_percent": "90", "full_disk_hours": "4"}, page())

	// The redirect back to the System page is followed.
	resp, err := http.PostForm(srv.URL+"/system/cleanup", url.Values{"keep_days": {"3"}, "disk_percent": {"80"}, "full_disk_hours": {"2"}})
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	assert.Equal(t, map[string]string{"keep_days": "3", "disk_percent": "80", "full_disk_hours": "2"}, page())
}

func TestSystemRetained_ContainerRemovedOutsideClocheLeavesTheList(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	seedKept(t, d, docker, systemtest.Run{ID: "r1", Container: "gone", Ended: time.Now()})
	seedKept(t, d, docker, systemtest.Run{ID: "r2", Container: "stays", Ended: time.Now()})
	h := retainedHandler(t, d, docker)
	require.Contains(t, serve(h, "GET", "/system").Body.String(), `data-container="gone"`)

	// Removed behind Cloche's back: it goes on the next scan.
	require.NoError(t, docker.Remove(context.Background(), "gone"))
	h.RescanRetained(context.Background())
	body := serve(h, "GET", "/system").Body.String()
	assert.NotContains(t, body, `data-container="gone"`)
	assert.Contains(t, body, `data-container="stays"`)
}

func TestSystemRetainedSection_OldestFirstTiesByIDAndConfirmWithoutSize(t *testing.T) {
	d := systemDaemon(t)
	now := time.Now()
	src := &heldScans{list: []web.RetainedContainer{
		{ContainerID: "c-new", Project: "alpha", KeptBecause: "failed", KeptSince: now.Add(-time.Hour)},
		{ContainerID: "c-b", Project: "alpha", KeptBecause: "failed", KeptSince: now.Add(-48 * time.Hour)},
		{ContainerID: "c-a", Project: "alpha", KeptBecause: "failed", KeptSince: now.Add(-48 * time.Hour)},
		{ContainerID: "c-old", Project: "beta", KeptBecause: "failed", KeptSince: now.Add(-72 * time.Hour)},
	}}
	h, err := web.NewHandler(d.Store, d.Store, web.WithRetainedContainerSource(src))
	require.NoError(t, err)
	t.Cleanup(h.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, h.WaitForRetainedScan(ctx))

	section := retainedPage(h)
	var ids []string
	for _, m := range retainedRows.FindAllStringSubmatch(section, -1) {
		ids = append(ids, m[1])
	}
	assert.Equal(t, []string{"c-old", "c-a", "c-b", "c-new"}, ids)
	assert.Contains(t, section, "Delete all retained containers for alpha? This removes 3 containers and cannot be undone.")
	assert.Contains(t, section, "This removes 1 container and cannot be undone.")
}

type stubProbe struct{ s web.HostStats }

func (p stubProbe) HostStats(string) web.HostStats { return p.s }

func TestSystemHostPanel_LiveSourceShowsProbeFigures(t *testing.T) {
	d := systemDaemon(t)
	h, err := web.NewHandler(d.Store, d.Store,
		web.WithHostResourcesSource(web.NewLiveHostResources(stubProbe{web.HostStats{DiskPercent: 88, CPUPercent: 12}}, t.TempDir(), nil)),
		web.WithEngineStatusConfig(web.EngineStatusConfig{DiskAlertPercent: 90}))
	require.NoError(t, err)
	host := panel(t, serve(h, "GET", "/system").Body.String(), "host")
	assert.Contains(t, host, "88%")
	assert.Contains(t, host, ">12%</dd>")
	assertNoSampleHost(t, host)
}

func TestSystemHostPanel_DefaultIsNotTheSample(t *testing.T) {
	d := systemDaemon(t)
	h, err := web.NewHandler(d.Store, d.Store, web.WithHostProbe(stubProbe{web.HostStats{DiskPercent: 88, CPUPercent: 12}}),
		web.WithEngineStatusConfig(web.EngineStatusConfig{DataDir: t.TempDir()}))
	require.NoError(t, err)
	host := panel(t, serve(h, "GET", "/system").Body.String(), "host")
	assert.Contains(t, host, "88%")
	assertNoSampleHost(t, host)
}

func assertNoSampleHost(t *testing.T, host string) {
	t.Helper()
	assert.NotContains(t, host, "466 of 512 GB")
	assert.NotContains(t, host, "2.4 · 2.1 · 1.9")
}

func TestSystemHostPanel_DefaultCPUMatchesStatusProbe(t *testing.T) {
	d := systemDaemon(t)
	h, err := web.NewHandler(d.Store, d.Store, web.WithHostProbe(stubProbe{web.HostStats{DiskPercent: 50, CPUPercent: 37}}),
		web.WithEngineStatusConfig(web.EngineStatusConfig{DataDir: t.TempDir()}))
	require.NoError(t, err)
	assert.Contains(t, panel(t, serve(h, "GET", "/system").Body.String(), "host"), ">37%</dd>")
}

// keptN seeds n kept containers of the project, named <prefix>0..n-1.
func keptN(t *testing.T, d *systemtest.Daemon, docker *systemtest.Docker, project, prefix string, n int) []string {
	t.Helper()
	var ids []string
	for i := 0; i < n; i++ {
		id := prefix + strconv.Itoa(i)
		seedKept(t, d, docker, systemtest.Run{ID: "run-" + id, Container: id, ProjectDir: "/work/" + project, Ended: time.Now()})
		ids = append(ids, id)
	}
	return ids
}

func serveCtx(h http.Handler, ctx context.Context, method, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, target, nil).WithContext(ctx))
	return w
}

func requireKeptFlag(t *testing.T, d *systemtest.Daemon, runID string, want bool) {
	t.Helper()
	run, err := d.Store.GetRun(context.Background(), runID)
	require.NoError(t, err)
	assert.Equal(t, want, run.ContainerKept, runID)
}

func TestSystemDeleteProjectContainers_ManyContainersAreAllRemoved(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	ids := keptN(t, d, docker, "cloche", "c", 70)
	keptN(t, d, docker, "weave", "w", 3)
	h := retainedHandler(t, d, docker)

	w := serve(h, "DELETE", "/system/projects/cloche/containers")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, docker.Removed(), 70)
	assert.Equal(t, "70", w.Header().Get("X-Removed-Count"))
	for _, id := range ids {
		assert.NotContains(t, w.Body.String(), `data-container="`+id+`"`)
	}
	assert.Contains(t, w.Body.String(), `data-container="w0"`)
	requireKeptFlag(t, d, "run-c69", false)
	requireKeptFlag(t, d, "run-w0", true)
}

func TestSystemDeleteProjectContainers_RequestCancelledMidDeleteStillRemovesAll(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	keptN(t, d, docker, "cloche", "c", 70)
	h := retainedHandler(t, d, docker)
	ctx, cancel := context.WithCancel(context.Background())
	var once sync.Once
	docker.OnRemove = func(string) { once.Do(cancel) }

	w := serveCtx(h, ctx, "DELETE", "/system/projects/cloche/containers")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Len(t, docker.Removed(), 70)
	// The reply goes to a client that is gone, so it does not wait for the rescan.
	requireKeptFlag(t, d, "run-c69", false)
}

func TestSystemDeleteContainer_RequestCancelledStillRemovesIt(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	keptN(t, d, docker, "cloche", "c", 2)
	h := retainedHandler(t, d, docker)
	ctx, cancel := context.WithCancel(context.Background())
	docker.OnRemove = func(string) { cancel() }

	w := serveCtx(h, ctx, "DELETE", "/system/containers/c0")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []string{"c0"}, docker.Removed())
	requireKeptFlag(t, d, "run-c0", false)
	requireKeptFlag(t, d, "run-c1", true)
}

func TestSystemDeleteProjectContainers_ManyFailuresAreSummarisedNotListed(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	ids := keptN(t, d, docker, "cloche", "c", 70)
	for _, id := range ids[:60] {
		docker.RemoveErr[id] = errors.New("device busy")
	}
	h := retainedHandler(t, d, docker)

	w := serve(h, "DELETE", "/system/projects/cloche/containers")
	require.Equal(t, http.StatusInternalServerError, w.Code)
	var reply struct {
		Error           string
		Removed, Failed int
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reply))
	assert.Contains(t, reply.Error, "60 of 70 could not be removed")
	assert.Equal(t, 1, strings.Count(reply.Error, "device busy"), "the reason once")
	assert.NotContains(t, reply.Error, "run-c1")
	assert.Equal(t, 10, reply.Removed)
	assert.Equal(t, 60, reply.Failed)
}

func TestSystemDeleteProjectContainers_DistinctReasonsEachOnceAndCapped(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	ids := keptN(t, d, docker, "cloche", "c", 8)
	for i, id := range ids {
		docker.RemoveErr[id] = fmt.Errorf("reason %d", i%5)
	}
	h := retainedHandler(t, d, docker)

	w := serve(h, "DELETE", "/system/projects/cloche/containers")
	var reply struct{ Error string }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reply))
	assert.Contains(t, reply.Error, "8 of 8 could not be removed")
	assert.Contains(t, reply.Error, "reason 0 (2 containers)")
	assert.Contains(t, reply.Error, "and 2 other reasons")
	assert.Equal(t, 1, strings.Count(reply.Error, "reason 0"))
}
