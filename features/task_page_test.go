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
	ctx.Step(`^the breadcrumb reads "([^"]*)"$`, w.breadcrumbReads)
	ctx.Step(`^the page shows the task title$`, w.showsTitle)
	ctx.Step(`^the page shows the actions "([^"]*)", "([^"]*)" and "([^"]*)"$`, w.showsActions)
	ctx.Step(`^the page shows the sections "([^"]*)", "([^"]*)", "([^"]*)" and "([^"]*)"$`, w.showsSections)
	ctx.Step(`^the facts row shows task id, project, tracker state with a link, workflow, first picked up and totals$`, w.factsRow)
	ctx.Step(`^the banner shows the "([^"]*)" pill$`, w.bannerPill)
	ctx.Step(`^each attempt row links to its Run page$`, w.attemptsLinkToRuns)
	ctx.Step(`^a "([^"]*)" link is shown$`, w.showsControl)
	ctx.Step(`^Related tasks are grouped under "([^"]*)", "([^"]*)" and "([^"]*)"$`, w.relatedGroups)
	ctx.Step(`^each related task shows its id, title and a state pill$`, w.relatedComplete)
	ctx.Step(`^History lists events newest first with timestamps$`, w.historyNewestFirst)
	ctx.Step(`^failure events are shown in the failure colour$`, w.failuresBad)
	ctx.Step(`^the viewport is 375 pixels wide$`, func() error { w.narrow = true; return nil })
	// "the page does not scroll horizontally" is shared; its binding in trends_page_test.go
	// calls w.noHorizontalScroll when this world holds the page.
	ctx.Step(`^every action is at least 44 pixels tall$`, w.actionsTall)

	// L2: real data, seeded into the store and a fake tracker.
	ctx.Step(`^task "([^"]*)" failed 3 times at "([^"]*)" and cloche still holds the claim$`, w.givenRepeatFailure)
	ctx.Step(`^the banner says it failed 3 times at "([^"]*)" and cloche still holds the claim$`, w.bannerSaysRepeatFailure)
	ctx.Step(`^task "([^"]*)" is (currently running|queued behind others|closed after a pass)$`, w.givenState)
	ctx.Step(`^task "([^"]*)" has (\d+) attempts$`, w.givenAttempts)
	ctx.Step(`^the Attempts table has (\d+) rows each showing outcome, duration and tokens$`, w.attemptRowsComplete)
	ctx.Step(`^task "([^"]*)" has a parent, blocks another task and has sibling tasks$`, w.givenRelations)
	ctx.Step(`^task "([^"]*)" has a failed attempt in its history$`, w.givenFailedAttempt)
	ctx.Step(`^task "([^"]*)" has no related tasks and no history events$`, w.givenBare)
	ctx.Step(`^Related tasks and History each show an empty-state message$`, w.emptyStates)
	ctx.Step(`^the page still renders every other section$`, w.otherSectionsRender)
	ctx.Step(`^task "([^"]*)" is held by cloche$`, w.givenHeld)
	ctx.Step(`^the operator chooses "([^"]*)" and confirms$`, w.chooseAndConfirm)
	ctx.Step(`^the claim is released and the page shows the updated state$`, w.claimReleased)
	ctx.Step(`^the operator opens the task page$`, w.operatorOpens)
	ctx.Step(`^the operator opens the task page for task "([^"]*)"$`, w.operatorOpensUnknown)
	ctx.Step(`^the response is a 404 page that links back to Status$`, w.notFoundPage)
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

func (w *taskPageWorld) givenRepeatFailure(task, step string) error {
	return w.given(task, taskSpec{states: failed(3), failStep: step, claimed: true})
}

func (w *taskPageWorld) givenState(task, state string) error {
	switch state {
	case "currently running":
		return w.given(task, taskSpec{states: []domain.RunState{domain.RunStateRunning}, claimed: true})
	case "queued behind others":
		return w.given(task, taskSpec{})
	}
	return w.given(task, taskSpec{states: []domain.RunState{domain.RunStateSucceeded}, closed: true})
}

func (w *taskPageWorld) givenAttempts(task string, n int) error {
	return w.given(task, taskSpec{states: failed(n), claimed: true})
}
func (w *taskPageWorld) givenRelations(task string) error {
	return w.given(task, taskSpec{relations: true})
}
func (w *taskPageWorld) givenFailedAttempt(task string) error {
	return w.given(task, taskSpec{states: failed(1), claimed: true})
}
func (w *taskPageWorld) givenBare(task string) error { return w.given(task, taskSpec{}) }
func (w *taskPageWorld) givenHeld(task string) error {
	return w.given(task, taskSpec{states: failed(1), claimed: true})
}

func (w *taskPageWorld) operatorOpens() error {
	if err := w.seed(); err != nil {
		return err
	}
	return w.expectOK(w.load(w.task))
}

func (w *taskPageWorld) operatorOpensUnknown(task string) error {
	w.project = "cloche"
	w.spec = taskSpec{noEntry: true}
	w.task = "some-other-task"
	if err := w.seed(); err != nil {
		return err
	}
	return w.load(task)
}

func (w *taskPageWorld) notFoundPage() error {
	if w.status != http.StatusNotFound {
		return fmt.Errorf("status %d, want 404", w.status)
	}
	if !strings.Contains(w.rd.page, "Task not found") || !regexp.MustCompile(`<a class="lnk" href="/">Back to Status</a>`).MatchString(w.rd.page) {
		return fmt.Errorf("404 page does not say so or has no link back to Status")
	}
	return nil
}

func (w *taskPageWorld) bannerSaysRepeatFailure(step string) error {
	b := w.all(`(?s)<div class="task-banner" role="status">(.*?)</div>`)
	if len(b) != 1 {
		return fmt.Errorf("no banner")
	}
	text := taskText(b[0])
	for _, want := range []string{"Failed 3 times", step, "still holds the claim"} {
		if !strings.Contains(text, want) {
			return fmt.Errorf("banner %q lacks %q", text, want)
		}
	}
	return nil
}

func (w *taskPageWorld) attemptRowsComplete(n int) error {
	rows := w.all(`(?s)<div class="row task-att" data-attempt="\d+">(.*?)</div>`)
	if len(rows) != n {
		return fmt.Errorf("%d attempt rows, want %d", len(rows), n)
	}
	re := regexp.MustCompile(`(?s)<span class="pill p-[a-z]+">[^<]+</span>.*<span class="mono">[^<]+</span>\s*<span class="num">[^<]+</span>`)
	for i, r := range rows {
		if !re.MatchString(r) {
			return fmt.Errorf("attempt row %d lacks outcome, duration or tokens: %s", i+1, r)
		}
	}
	return nil
}

func (w *taskPageWorld) emptyStates() error {
	for _, want := range []string{"No related tasks.", "No history yet."} {
		if !strings.Contains(w.rd.page, want) {
			return fmt.Errorf("page has no empty-state message %q", want)
		}
	}
	return nil
}

func (w *taskPageWorld) otherSectionsRender() error {
	return w.showsSections("Description", "Attempts", "Related tasks", "History")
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

func (w *taskPageWorld) claimReleased() error {
	if len(w.tp.released) != 1 || w.tp.released[0] != w.task {
		return fmt.Errorf("daemon released %v, want [%s]", w.tp.released, w.task)
	}
	if err := w.expectOK(w.load(w.task)); err != nil {
		return err
	}
	if !strings.Contains(w.rd.page, "Cloche does not hold a claim on this task.") {
		return fmt.Errorf("page does not show the claim as released")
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

func (w *taskPageWorld) breadcrumbReads(want string) error {
	crumbs := w.all(`(?s)<nav class="crumbs"[^>]*>(.*?)</nav>`)
	if len(crumbs) != 1 {
		return fmt.Errorf("want one breadcrumb, found %d", len(crumbs))
	}
	if got := taskText(crumbs[0]); got != want {
		return fmt.Errorf("breadcrumb reads %q, want %q", got, want)
	}
	return nil
}

func (w *taskPageWorld) showsTitle() error {
	h1 := w.all(`(?s)<h1[^>]*>(.*?)</h1>`)
	if len(h1) != 1 || taskText(h1[0]) == "" {
		return fmt.Errorf("no task title (h1): %v", h1)
	}
	return nil
}

func (w *taskPageWorld) showsActions(a, b, c string) error {
	buttons := w.all(`(?s)<div class="task-actions">(.*?)</div>`)
	if len(buttons) != 1 {
		return fmt.Errorf("no actions block")
	}
	for _, label := range []string{a, b, c} {
		if !strings.Contains(buttons[0], ">"+label+"</button>") {
			return fmt.Errorf("no %q action", label)
		}
	}
	return nil
}

func (w *taskPageWorld) showsSections(a, b, c, d string) error {
	labels := []string{a, b, c, d}
	have := w.all(`(?s)<h2 id="[^"]*" class="sec-title">(.*?)</h2>`)
	for _, label := range labels {
		found := false
		for _, h := range have {
			if strings.HasPrefix(taskText(h), label) {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("no %q section; have %q", label, have)
		}
	}
	return nil
}

func (w *taskPageWorld) factsRow() error {
	facts := w.all(`(?s)<dl class="task-facts">(.*?)</dl>`)
	if len(facts) != 1 {
		return fmt.Errorf("no facts row")
	}
	for _, label := range []string{"Task ID", "Project", "Tracker", "Workflow", "First picked up", "Total so far"} {
		if !strings.Contains(facts[0], "<dt>"+label+"</dt>") {
			return fmt.Errorf("facts row has no %q", label)
		}
	}
	if !regexp.MustCompile(`<dt>Tracker</dt><dd>[^<]*<a class="lnk" href="[^"]+">`).MatchString(facts[0]) {
		return fmt.Errorf("tracker fact has no link")
	}
	return nil
}

func (w *taskPageWorld) bannerPill(label string) error {
	if !regexp.MustCompile(`<div class="task-banner"[^>]*><span class="pill [^"]*">` + regexp.QuoteMeta(label) + `</span>`).MatchString(w.rd.page) {
		return fmt.Errorf("no %q pill in the banner", label)
	}
	return nil
}

func (w *taskPageWorld) attemptsLinkToRuns() error {
	rows := w.all(`(?s)<div class="row task-att" data-attempt="\d+">(.*?)</div>`)
	if len(rows) == 0 {
		return fmt.Errorf("no attempt rows")
	}
	want := regexp.MustCompile(`href="/` + regexp.QuoteMeta(w.project) + `/tasks/` + regexp.QuoteMeta(w.task) + `/runs/[^"/]+"`)
	for i, r := range rows {
		if !want.MatchString(r) {
			return fmt.Errorf("attempt row %d does not link to its Run page: %s", i+1, r)
		}
	}
	return nil
}

func (w *taskPageWorld) showsControl(label string) error {
	if !regexp.MustCompile(`>` + regexp.QuoteMeta(label) + `</(a|button)>`).MatchString(w.rd.page) {
		return fmt.Errorf("no %q control", label)
	}
	return nil
}

func (w *taskPageWorld) relatedGroups(a, b, c string) error {
	got := w.all(`<div class="task-rel-group"[^>]*>([^<]*)</div>`)
	if strings.Join(got, "|") != strings.Join([]string{a, b, c}, "|") {
		return fmt.Errorf("related groups are %q, want %q, %q, %q", got, a, b, c)
	}
	return nil
}

func (w *taskPageWorld) relatedComplete() error {
	rows := w.all(`(?s)<div class="row task-rel">(.*?)</div>`)
	if len(rows) == 0 {
		return fmt.Errorf("no related tasks")
	}
	re := regexp.MustCompile(`(?s)<span class="mono">[^<]+</span> <span>[^<]+</span></a>\s*<span class="pill p-[a-z]+">[^<]+</span>`)
	for i, r := range rows {
		if !re.MatchString(r) {
			return fmt.Errorf("related task %d lacks an id, title or state pill: %s", i+1, r)
		}
	}
	return nil
}

func (w *taskPageWorld) historyEvents() ([]string, error) {
	items := w.all(`(?s)<li[^>]*><span class="mono">([^<]*)</span>`)
	if len(items) == 0 {
		return nil, fmt.Errorf("no history events")
	}
	return items, nil
}

func (w *taskPageWorld) historyNewestFirst() error {
	times, err := w.historyEvents()
	if err != nil {
		return err
	}
	var prev time.Time
	for i, s := range times {
		t, err := time.Parse("Jan 2, 15:04", s)
		if err != nil {
			return fmt.Errorf("history event %d has no timestamp: %q", i+1, s)
		}
		if i > 0 && t.After(prev) {
			return fmt.Errorf("history is not newest first: %q after %q", s, times[i-1])
		}
		prev = t
	}
	return nil
}

func (w *taskPageWorld) failuresBad() error {
	bad := w.all(`(?s)<li class="bad" data-kind="failure">(.*?)</li>`)
	if len(bad) == 0 {
		return fmt.Errorf("no failure events marked")
	}
	for _, b := range bad {
		if !strings.Contains(strings.ToLower(taskText(b)), "fail") {
			return fmt.Errorf("event marked as a failure does not say so: %s", b)
		}
	}
	return w.rd.wantDeclared(".rd .task-history li.bad", "color", "var(--bad)")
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
