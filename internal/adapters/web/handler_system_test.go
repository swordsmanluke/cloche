package web_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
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
func (brokenContainers) DeleteRetainedContainer(context.Context, string) error { return errNoDocker }
func (brokenContainers) DeleteProjectContainers(context.Context, string) error { return errNoDocker }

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
	docker.Add(run.Container, 1<<30)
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
	assert.Contains(t, w.Body.String(), "13 · 32 GB")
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
	assert.Contains(t, body, "1 · 1.0 GB")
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
	docker.SizeErr["c1"], docker.InspectErr["c1"] = errNoDocker, errNoDocker
	h := retainedHandler(t, d, docker)

	body := serve(h, "GET", "/system").Body.String()
	assert.Contains(t, body, "1 · size unknown")
	assert.Contains(t, body, `class="num">unknown</span>`)
	assert.Contains(t, body, "Docker could not report every size.")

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

func (s *heldScans) DeleteRetainedContainer(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, c := range s.list {
		if c.ContainerID == id {
			s.list = append(s.list[:i:i], s.list[i+1:]...)
			break
		}
	}
	return nil
}
func (s *heldScans) DeleteProjectContainers(context.Context, string) error { return nil }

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
		{ContainerID: "cont-alpha", Project: "alpha", KeptBecause: "failed", SizeBytes: 1 << 30},
		{ContainerID: "cont-beta", Project: "beta", KeptBecause: "failed", SizeBytes: 1 << 30}}}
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
