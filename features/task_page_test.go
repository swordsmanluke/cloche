package features_test

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initTaskPageScenarios) }

// Every step is pending until the layer that owns it lands:
//
//	L1 (surface, fixture data; now seeded real data): layout, facts, tables, colours, responsiveness
//	L2 (real data, working actions): banner states, empty states, actions, 404
func initTaskPageScenarios(ctx *godog.ScenarioContext) {
	// L1: the real handler on its sample data. There is no browser here, so the
	// scroll and size steps check the served markup and stylesheet;
	// web-redesign-layout.test.js measures the rendered pages.
	w := &taskPageWorld{}
	activeTaskPage = w
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = taskPageWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.rd.close()
		return c, nil
	})
	ctx.Step(`^the task page for task "([^"]*)" in project "([^"]*)" is open$`, w.open)
	ctx.Step(`^the viewport is 375 pixels wide$`, func() error { w.narrow = true; return nil })
	// "the page does not scroll horizontally" is shared; its binding in trends_page_test.go
	// calls w.noHorizontalScroll when this world holds the page.
	ctx.Step(`^every action is at least 44 pixels tall$`, w.actionsTall)

	// L2: real data, seeded into the store and a fake tracker.
}

// activeTaskPage is the world of the scenario set up by initTaskPageScenarios.
var activeTaskPage *taskPageWorld

type taskPageWorld struct {
	rd      webRedesignWorld
	project string
	task    string
	narrow  bool

	spec   taskSpec
	tp     *fakeTaskTracker
	status int
}

// taskSpec describes the task the scenario's Given steps set up.
type taskSpec struct {
	states    []domain.RunState // one top-level run per attempt, oldest first
	failStep  string            // "workflow > step" the failed runs stopped at
	claimed   bool
	closed    bool
	relations bool
	noEntry   bool
}

// fakeTaskTracker is the tracker and daemon the features run against: an
// in-memory task list that records the actions the page calls.
type fakeTaskTracker struct {
	tasks    []web.TaskEntry
	released []string
}

func (f *fakeTaskTracker) GetLoopTasks(string) []web.TaskEntry { return f.tasks }
func (f *fakeTaskTracker) ReleaseTask(_ context.Context, _, id string) error {
	for i := range f.tasks {
		if f.tasks[i].ID == id {
			f.tasks[i].Assigned, f.tasks[i].Status = false, "open"
		}
	}
	f.released = append(f.released, id)
	return nil
}
func (f *fakeTaskTracker) CloseTask(context.Context, string, string) error { return nil }
func (f *fakeTaskTracker) RunOnce(context.Context, string, string, string, string) (string, error) {
	return "run-once", nil
}

func (w *taskPageWorld) dir() string { return "/work/" + w.project }

// seed writes the spec into the store and the fake tracker, then serves the handler.
func (w *taskPageWorld) seed() error {
	store, err := w.rd.openStore()
	if err != nil {
		return err
	}
	ctx := context.Background()
	base := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	// A run of another task makes the project known even when this task has none.
	other := domain.NewRun("run-other", "develop")
	other.ProjectDir, other.TaskID = w.dir(), "other-task"
	if err := store.CreateRun(ctx, other); err != nil {
		return err
	}
	wfName, step := "develop", "test"
	if parts := strings.SplitN(w.spec.failStep, " > ", 2); len(parts) == 2 {
		wfName, step = parts[0], parts[1]
	}
	for i, st := range w.spec.states {
		r := domain.NewRun(fmt.Sprintf("run-%d", i+1), wfName)
		r.ProjectDir, r.TaskID, r.State = w.dir(), w.task, st
		r.StartedAt = base.Add(time.Duration(i) * time.Hour)
		if st != domain.RunStateRunning {
			r.CompletedAt = r.StartedAt.Add(10 * time.Minute)
		}
		if err := store.CreateRun(ctx, r); err != nil {
			return err
		}
		if err := store.UpdateRun(ctx, r); err != nil {
			return err
		}
		if st == domain.RunStateFailed {
			if err := store.SaveCapture(ctx, r.ID, &domain.StepExecution{StepName: step, Result: "fail", StartedAt: r.StartedAt, CompletedAt: r.CompletedAt}); err != nil {
				return err
			}
		}
	}
	w.tp = &fakeTaskTracker{}
	if !w.spec.noEntry {
		status := "open"
		if w.spec.claimed {
			status = "in-progress"
		}
		if w.spec.closed {
			status = "closed"
		}
		entry := web.TaskEntry{ID: w.task, Title: "Task " + w.task, Status: status, Assigned: w.spec.claimed, Metadata: map[string]string{"url": "https://tracker.example/" + w.task}, Description: "Tracker text for " + w.task + "."}
		w.tp.tasks = append(w.tp.tasks, entry)
		if w.spec.relations {
			w.tp.tasks[0].Metadata = map[string]string{"url": "https://tracker.example/" + w.task, "parent": "demo-parent", "blocks": "demo-next"}
			w.tp.tasks = append(w.tp.tasks,
				web.TaskEntry{ID: "demo-parent", Title: "Parent task", Status: "open"},
				web.TaskEntry{ID: "demo-next", Title: "Next task", Status: "open"},
				web.TaskEntry{ID: "demo-sibling", Title: "Sibling task", Status: "closed", Metadata: map[string]string{"parent": "demo-parent"}})
			w.tp.tasks[0].Metadata["parent"] = "demo-parent"
		}
	}
	return w.serve()
}

func (w *taskPageWorld) serve() error {
	if w.rd.server != nil {
		return nil
	}
	h, err := web.NewHandler(w.rd.store, w.rd.store, web.WithTaskProvider(w.tp))
	if err != nil {
		return err
	}
	w.rd.server = httptest.NewServer(h)
	w.rd.css, err = w.rd.get("/static/style.css")
	return err
}

// load fetches the task page, keeping the status code (a 404 is a page too).
func (w *taskPageWorld) load(task string) error {
	path := "/" + w.project + "/tasks/" + task
	resp, err := http.Get(w.rd.server.URL + path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	w.rd.path, w.rd.page, w.status = path, string(body), resp.StatusCode
	return err
}

// open is the L1 Given: the task as a failing, claimed one with relatives.
func (w *taskPageWorld) open(task, project string) error {
	w.project, w.task = project, task
	w.spec = taskSpec{states: []domain.RunState{domain.RunStateFailed, domain.RunStateFailed, domain.RunStateFailed}, failStep: "develop > test", claimed: true, relations: true}
	if err := w.seed(); err != nil {
		return err
	}
	return w.expectOK(w.load(task))
}

func (w *taskPageWorld) expectOK(err error) error {
	if err == nil && w.status != http.StatusOK {
		return fmt.Errorf("GET %s: status %d", w.rd.path, w.status)
	}
	return err
}

func (w *taskPageWorld) given(task string, spec taskSpec) error {
	w.project, w.task, w.spec = "cloche", task, spec
	return nil
}

func failed(n int) []domain.RunState {
	s := make([]domain.RunState, n)
	for i := range s {
		s[i] = domain.RunStateFailed
	}
	return s
}

func (w *taskPageWorld) operatorOpens() error {
	if err := w.seed(); err != nil {
		return err
	}
	return w.expectOK(w.load(w.task))
}

// chooseAndConfirm does what the page's button does once the operator confirms:
// it checks the button asks first, then posts to the daemon API.
func (w *taskPageWorld) chooseAndConfirm(label string) error {
	if err := w.operatorOpens(); err != nil {
		return err
	}
	if !regexp.MustCompile(`data-action="release" data-confirm="[^"]+">` + regexp.QuoteMeta(label) + `</button>`).MatchString(w.rd.page) {
		return fmt.Errorf("%q is not an enabled button that asks for confirmation", label)
	}
	resp, err := http.Post(w.rd.server.URL+"/api/projects/"+w.project+"/tasks/"+w.task+"/release", "application/json", nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("release returned %d", resp.StatusCode)
	}
	return nil
}

var (
	taskTagRe = regexp.MustCompile(`<[^>]*>`)
	taskWSRe  = regexp.MustCompile(`\s+`)
)

// text is markup as a reader sees it: tags dropped, entities decoded, spaces collapsed.
func taskText(markup string) string {
	return strings.TrimSpace(taskWSRe.ReplaceAllString(html.UnescapeString(taskTagRe.ReplaceAllString(markup, " ")), " "))
}

// all returns the first capture group of every match of re in the page.
func (w *taskPageWorld) all(re string) []string {
	var out []string
	for _, m := range regexp.MustCompile(re).FindAllStringSubmatch(w.rd.page, -1) {
		out = append(out, m[1])
	}
	return out
}

// noHorizontalScroll checks the markup and stylesheet that keep the page from
// scrolling sideways: a device-width viewport, wrapping header and columns, and
// the attempts table scrolling inside its own panel.
func (w *taskPageWorld) noHorizontalScroll() error {
	if !strings.Contains(w.rd.page, `content="width=device-width, initial-scale=1"`) {
		return fmt.Errorf("no device-width viewport")
	}
	for _, d := range [][3]string{
		{".rd .panel", "overflow-x", "auto"},
		{".rd .panel", "min-width", "0"},
		{".rd-header", "flex-wrap", "wrap"},
		{".rd .task-cols", "flex-wrap", "wrap"},
		{".rd .task-left", "min-width", "0"},
		{".rd .task-right", "min-width", "0"},
		{".rd .task-actions", "flex-wrap", "wrap"},
	} {
		if err := w.rd.wantDeclared(d[0], d[1], d[2]); err != nil {
			return err
		}
	}
	return nil
}

func (w *taskPageWorld) actionsTall() error {
	if err := w.rd.wantDeclared(".rd .btn", "min-height", "44px"); err != nil {
		return err
	}
	return w.rd.wantDeclared(".rd .lnk", "min-height", "44px")
}
