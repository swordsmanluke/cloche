package features_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
	"net/http/httptest"
)

func init() { registerScenarios(initStatusRunningTableScenarios) }

// initStatusRunningTableScenarios binds every step of
// status_running_table.feature. The steps build real runs, tasks, attempts and
// step captures in a sqlite store and a real project workflow on disk, drive
// the real handler, and check the served markup and stylesheet (no browser
// here; web-redesign-layout.test.js measures rendering). Only the daemon's
// loop occupancy and its stop/release actions are stood in for.
// activeRunningTable is the running-table scenarios' world, for the step
// bindings the two Status features share.
var activeRunningTable *statusWorld

func initStatusRunningTableScenarios(ctx *godog.ScenarioContext) {
	w := &statusWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = statusWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.rd.close()
		return c, nil
	})

	ctx.Step(`^(\d+) runs are running and (\d+) run is queued, one of the running runs on a retry$`, w.sampleData)
	ctx.Step(`^(\d+) runs are running and (\d+) run is queued$`, w.sampleData)
	ctx.Step(`^(\d+) runs are running$`, func(n int) error { return w.sampleData(n, 1) })
	// "the user opens the Status page" and "the user tabs through the Status page"
	// are shared with status_engine_strip.feature; its binding calls w.open here
	// when this world is set up (see stripWorld.openStatusPage).
	activeRunningTable = w
	ctx.Step(`^the heading reads "([^"]*)"$`, w.headingReads)
	ctx.Step(`^each running row shows the task title, "([^"]*)", workflow, current step, time in step and tokens$`, w.rowsShowDetails)
	ctx.Step(`^each running row has a Cancel button$`, w.rowsHaveCancel)
	ctx.Step(`^a running run on step (\d+) of (\d+)$`, w.runOnStep)
	ctx.Step(`^its progress is an image labelled "([^"]*)"$`, w.progressLabelled)
	ctx.Step(`^its segments are marked done, current and todo in the page itself, not by colour alone$`, w.segmentsMarked)
	ctx.Step(`^a running run whose earlier step failed and was retried within the run$`, w.runWithFailedStep)
	ctx.Step(`^the failed segment is distinguishable from the done segments by label as well as colour$`, w.failedSegmentLabelled)
	ctx.Step(`^a running run on its first attempt$`, func() error { return w.runOnAttempt(1) })
	ctx.Step(`^a running run on attempt (\d+)$`, func(n int) error { return w.runOnAttempt(n) })
	ctx.Step(`^its attempt pill reads "([^"]*)"$`, w.attemptPillReads)
	ctx.Step(`^a run that has waited (\d+) minutes for a slot$`, w.queuedWaited)
	ctx.Step(`^below the Running table a row shows the pill "([^"]*)"$`, w.queuedPill)
	ctx.Step(`^the row reads "([^"]*)"$`, w.queuedRowReads)
	ctx.Step(`^the row has a Cancel button$`, w.queuedRowHasCancel)
	ctx.Step(`^a running run for task "([^"]*)"$`, w.runForTask)
	ctx.Step(`^the user presses Cancel on that run$`, w.pressCancel)
	ctx.Step(`^a confirmation names "([^"]*)"$`, w.confirmationNames)
	ctx.Step(`^confirming cancels that run and no other$`, w.confirmCancelsOnlyThat)
	ctx.Step(`^dismissing the confirmation leaves the run running$`, w.dismissLeavesRun)
	ctx.Step(`^a queued run for task "([^"]*)"$`, w.queuedForTask)
	ctx.Step(`^the user cancels it and confirms$`, w.cancelQueued)
	ctx.Step(`^the Status page no longer lists it as queued$`, w.noLongerQueued)
	ctx.Step(`^no runs are running and none are queued$`, func() error {
		return w.setup()
	})
	ctx.Step(`^an empty state with a next action is shown instead of the table$`, w.emptyState)
	ctx.Step(`^the user views the Status page at widths from 375px to 1440px$`, w.open)
	ctx.Step(`^the page itself never scrolls horizontally$`, w.noPageScroll)
	ctx.Step(`^the Running table scrolls inside its panel when it is too wide$`, w.tableScrollsInPanel)
	ctx.Step(`^the progress segments, attempt pills and Cancel buttons each take focus with a visible focus indicator$`, w.focusable)
}

// statusWorld is one scenario's daemon state: real runs in a real store, a
// stub of the loop's occupancy, and recorders for the stop/release actions the
// handler invokes.
type statusWorld struct {
	rd       webRedesignWorld
	dir      string
	occ      web.LoopOccupancy
	ready    bool
	steps    int // steps in the fixture workflow (default 6)
	stopped  []string
	released []string
}

var statusStepNames = []string{"plan", "code", "test", "review", "docs", "ship", "tidy", "wrap"}

const statusDefaultSteps = 6

// statusOccupancy stands in for the daemon's in-memory orchestration loop.
type statusOccupancy struct{ w *statusWorld }

func (o statusOccupancy) LoopOccupancySnapshot(dir string) (web.LoopOccupancy, bool) {
	return o.w.occ, dir == o.w.dir
}
func (o statusOccupancy) AllLoopOccupancy() []web.ProjectOccupancy {
	return []web.ProjectOccupancy{{ProjectDir: o.w.dir}}
}

// statusTasks records release requests and, like the loop would, drops the
// released task from the queue.
type statusTasks struct {
	web.TaskProvider
	w *statusWorld
}

func (t statusTasks) ReleaseTask(_ context.Context, _ string, taskID string) error {
	t.w.released = append(t.w.released, taskID)
	var keep []web.QueuedItem
	for _, q := range t.w.occ.Queued {
		if q.TaskID != taskID {
			keep = append(keep, q)
		}
	}
	t.w.occ.Queued = keep
	return nil
}

// setup creates the empty daemon state: 5 slots, a project with a workflow
// of w.steps steps.
func (w *statusWorld) setup() error {
	if w.ready {
		return nil
	}
	if _, err := w.rd.openStore(); err != nil {
		return err
	}
	root, err := os.MkdirTemp("", "status-project")
	if err != nil {
		return err
	}
	w.dir = filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(w.dir, ".cloche"), 0o755); err != nil {
		return err
	}
	var sb strings.Builder
	sb.WriteString("workflow develop {\n")
	if w.steps == 0 {
		w.steps = statusDefaultSteps
	}
	names := statusStepNames[:w.steps]
	for _, n := range names {
		fmt.Fprintf(&sb, "  step %s {\n    run = \"true\"\n    results = [success, fail]\n  }\n", n)
	}
	for i, n := range names {
		next := "done"
		if i+1 < len(names) {
			next = names[i+1]
		}
		fmt.Fprintf(&sb, "  %s:success -> %s\n  %s:fail -> abort\n", n, next, n)
	}
	sb.WriteString("}\n")
	if err := os.WriteFile(filepath.Join(w.dir, ".cloche", "develop.cloche"), []byte(sb.String()), 0o644); err != nil {
		return err
	}
	// The project is known to the daemon from an earlier finished run, so its
	// slug resolves in the release endpoint even with nothing running.
	prev := domain.NewRun("run-earlier", "develop")
	prev.ProjectDir, prev.State = w.dir, domain.RunStateSucceeded
	if err := w.rd.store.CreateRun(context.Background(), prev); err != nil {
		return err
	}
	w.occ = web.LoopOccupancy{MaxConcurrency: 5}
	w.ready = true
	return nil
}

func (w *statusWorld) open() error {
	if err := w.setup(); err != nil {
		return err
	}
	store, _ := w.rd.openStore()
	h, err := web.NewHandler(store, store,
		web.WithTaskStore(store),
		web.WithOccupancyProvider(statusOccupancy{w}),
		web.WithTaskProvider(statusTasks{w: w}),
		web.WithStopRunFunc(func(_ context.Context, taskID string) error {
			w.stopped = append(w.stopped, taskID)
			return nil
		}))
	if err != nil {
		return err
	}
	if w.rd.server != nil {
		w.rd.server.Close()
	}
	w.rd.server = httptest.NewServer(h)
	if w.rd.css, err = w.rd.get("/static/style.css"); err != nil {
		return err
	}
	return w.rd.open("/")
}

// addRun records a running run for task id: steps done before `current`
// (0-based) succeeded, except those in failed, which failed once and were
// retried; the run is in a slot with `attempts` attempts on its task.
func (w *statusWorld) addRun(id string, total, current, attempts int, failed ...int) error {
	if err := w.setup(); err != nil {
		return err
	}
	store, _ := w.rd.openStore()
	ctx := context.Background()
	if err := store.SaveTask(ctx, &domain.Task{ID: id, Title: "Title of " + id, Source: domain.TaskSourceExternal, ProjectDir: w.dir, CreatedAt: time.Now()}); err != nil {
		return err
	}
	var attID string
	for i := 1; i <= attempts; i++ {
		attID = fmt.Sprintf("%s-a%d", id, i)
		if err := store.SaveAttempt(ctx, &domain.Attempt{ID: attID, TaskID: id, StartedAt: time.Now().Add(time.Duration(i-30) * time.Minute), Result: domain.AttemptResultRunning}); err != nil {
			return err
		}
	}
	runID := "run-" + id
	run := domain.NewRun(runID, "develop")
	run.ProjectDir, run.TaskID, run.AttemptID = w.dir, id, attID
	run.State, run.StartedAt = domain.RunStateRunning, time.Now().Add(-20*time.Minute)
	run.ActiveSteps = []string{statusStepNames[current]}
	if err := store.CreateRun(ctx, run); err != nil {
		return err
	}
	save := func(step int, result string) error {
		now := time.Now()
		e := &domain.StepExecution{StepName: statusStepNames[step], Result: result, StartedAt: now.Add(-6 * time.Minute), CompletedAt: now.Add(-5 * time.Minute),
			Usage: &domain.TokenUsage{InputTokens: 1000, OutputTokens: 200, AgentName: "claude"}}
		return store.SaveCapture(ctx, runID, e)
	}
	for i := 0; i < current; i++ {
		for _, f := range failed {
			if f == i {
				if err := save(i, "fail"); err != nil {
					return err
				}
			}
		}
		if err := save(i, "success"); err != nil {
			return err
		}
	}
	if err := store.SaveCapture(ctx, runID, &domain.StepExecution{StepName: statusStepNames[current], StartedAt: time.Now().Add(-90 * time.Second)}); err != nil {
		return err
	}
	w.occ.Slots = append(w.occ.Slots, web.OccupancySlot{Index: len(w.occ.Slots), RunID: runID, TaskID: id, CurrentStep: statusStepNames[current]})
	return nil
}

func (w *statusWorld) addQueued(taskID string, minutes int) error {
	if err := w.setup(); err != nil {
		return err
	}
	w.occ.Queued = append(w.occ.Queued, web.QueuedItem{TaskID: taskID, Reason: "capacity",
		Since: time.Now().Add(-time.Duration(minutes)*time.Minute - 5*time.Second).UTC().Format(time.RFC3339)})
	return nil
}

func (w *statusWorld) sampleData(running, queued int) error {
	for i := 0; i < running; i++ {
		attempts := 1
		if i == 1 {
			attempts = 2 // one run is on a retry
		}
		if err := w.addRun(fmt.Sprintf("task-%d", i+1), 6, i%5+1, attempts); err != nil {
			return err
		}
	}
	for i := 0; i < queued; i++ {
		if err := w.addQueued(fmt.Sprintf("queued-%d", i+1), 3); err != nil {
			return err
		}
	}
	return nil
}

var (
	statusHeadingRe = regexp.MustCompile(`<h2 id="running-title"[^>]*>(.*?)</h2>`)
	statusTagRe     = regexp.MustCompile(`<[^>]*>`)
	statusRowRe     = regexp.MustCompile(`(?s)<div class="row status-row">(.*?)\n\s*</div>`)
	statusQueuedRe  = regexp.MustCompile(`(?s)<div class="row status-queued">(.*?)\n\s*</div>`)
)

func statusText(s string) string { return strings.TrimSpace(statusTagRe.ReplaceAllString(s, "")) }

func (w *statusWorld) heading() string {
	m := statusHeadingRe.FindStringSubmatch(w.rd.page)
	if m == nil {
		return ""
	}
	return statusText(m[1])
}

func (w *statusWorld) rows() []string {
	var out []string
	for _, m := range statusRowRe.FindAllStringSubmatch(w.rd.page, -1) {
		out = append(out, m[1])
	}
	return out
}

func (w *statusWorld) headingReads(want string) error {
	if got := w.heading(); got != want {
		return fmt.Errorf("heading is %q, want %q", got, want)
	}
	return nil
}

func (w *statusWorld) rowsShowDetails(idProject string) error {
	rows := w.rows()
	if len(rows) == 0 {
		return fmt.Errorf("no running rows")
	}
	for _, r := range rows {
		text := statusText(r)
		for _, re := range []string{`class="status-title">[^<]+`, `class="mono status-sub">[^<]+ · <a class="proj-link" href="/[^"]+">[^<]+</a>`, `<span>[a-z-]+</span>`, `<span class="mono">[a-z-]+</span>`, `<span class="mono">\d+[smh]`, `<span class="num">[\d.]+k?</span>`} {
			if !regexp.MustCompile(re).MatchString(r) {
				return fmt.Errorf("row lacks %s: %s", re, text)
			}
		}
	}
	return nil
}

func (w *statusWorld) rowsHaveCancel() error {
	for _, r := range w.rows() {
		if !strings.Contains(r, `<button type="button" class="btn" data-cancel-target=`) {
			return fmt.Errorf("a running row has no Cancel button")
		}
	}
	return nil
}

func (w *statusWorld) runOnStep(n, total int) error {
	if w.ready || total > len(statusStepNames) {
		return fmt.Errorf("cannot size the fixture workflow to %d steps", total)
	}
	w.steps = total
	return w.addRun("t-step", total, n-1, 1)
}

func (w *statusWorld) progressLabelled(label string) error {
	// The label goes on to name the current step: "Step 3 of 6, implement".
	if !strings.Contains(w.rd.page, `role="img" tabindex="0" aria-label="`+label+`"`) && !strings.Contains(w.rd.page, `role="img" tabindex="0" aria-label="`+label+`, `) {
		return fmt.Errorf("no progress image labelled %q", label)
	}
	return nil
}

func (w *statusWorld) segmentsMarked() error {
	for _, state := range []string{"done", "current", "todo"} {
		if !strings.Contains(w.rd.page, `data-state="`+state+`" title="Step `) {
			return fmt.Errorf("no segment marked %s", state)
		}
	}
	return nil
}

func (w *statusWorld) runWithFailedStep() error {
	return w.addRun("t-fail", 6, 3, 1, 1)
}

func (w *statusWorld) failedSegmentLabelled() error {
	if !strings.Contains(w.rd.page, `data-state="failed" title="Step 2: failed"`) {
		return fmt.Errorf("failed segment has no text marker")
	}
	if !strings.Contains(w.rd.page, `1 failed`) {
		return fmt.Errorf("progress label does not mention the failed step")
	}
	return w.rd.wantDeclared(".rd .seg-failed", "height", "14px")
}

func (w *statusWorld) runOnAttempt(n int) error {
	return w.addRun("t-att", 6, 2, n)
}

func (w *statusWorld) attemptPillReads(label string) error {
	if !strings.Contains(w.rd.page, `tabindex="0">`+label+`</span>`) {
		return fmt.Errorf("no attempt pill %q", label)
	}
	return nil
}

func (w *statusWorld) queuedWaited(minutes int) error {
	return w.addQueued("id", minutes)
}

func (w *statusWorld) queuedRow() (string, error) {
	m := statusQueuedRe.FindStringSubmatch(w.rd.page)
	if m == nil {
		return "", fmt.Errorf("no queued row")
	}
	if strings.Index(w.rd.page, "status-queued") < strings.LastIndex(w.rd.page, `class="row status-row"`) {
		return "", fmt.Errorf("queued row is above the Running table rows")
	}
	return m[1], nil
}

func (w *statusWorld) queuedPill(pill string) error {
	r, err := w.queuedRow()
	if err != nil {
		return err
	}
	if !strings.Contains(r, `>`+pill+`</span>`) {
		return fmt.Errorf("queued row has no pill %q", pill)
	}
	return nil
}

func (w *statusWorld) queuedRowReads(want string) error {
	r, err := w.queuedRow()
	if err != nil {
		return err
	}
	if !strings.Contains(statusText(r), want) {
		return fmt.Errorf("queued row %q does not read %q", statusText(r), want)
	}
	return nil
}

func (w *statusWorld) queuedRowHasCancel() error {
	r, err := w.queuedRow()
	if err != nil {
		return err
	}
	if !strings.Contains(r, `class="btn" data-cancel-target=`) {
		return fmt.Errorf("queued row has no Cancel button")
	}
	return nil
}

func (w *statusWorld) runForTask(id string) error {
	if err := w.addRun(id, 6, 2, 1); err != nil {
		return err
	}
	return w.addRun("other-task", 6, 2, 1)
}

func (w *statusWorld) pressCancel() error { return w.open() }

func (w *statusWorld) confirmationNames(id string) error {
	if !strings.Contains(w.rd.page, `data-cancel-target="`+id+`"`) {
		return fmt.Errorf("no Cancel button targets %q", id)
	}
	js, err := os.ReadFile("../internal/adapters/web/static/status.js")
	if err != nil {
		return err
	}
	if !regexp.MustCompile(`window\.confirm\([^)]*target`).Match(js) {
		return fmt.Errorf("status.js confirmation does not name the target")
	}
	return nil
}

func (w *statusWorld) confirmCancelsOnlyThat() error {
	// What the page script posts once the user confirms.
	url := `/api/runs/run-weaver-pd2/stop`
	if strings.Count(w.rd.page, `data-stop-url="`+url+`"`) != 1 {
		return fmt.Errorf("Cancel for weaver-pd2 does not stop its own run exactly once")
	}
	if err := w.post(url); err != nil {
		return err
	}
	if len(w.stopped) != 1 || w.stopped[0] != "weaver-pd2" {
		return fmt.Errorf("stopped %v, want only weaver-pd2", w.stopped)
	}
	return nil
}

// post sends what status.js sends when a Cancel is confirmed.
func (w *statusWorld) post(path string) error {
	resp, err := http.Post(w.rd.server.URL+path, "application/json", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("POST %s: %s", path, resp.Status)
	}
	return nil
}

func (w *statusWorld) cancelQueued() error {
	if err := w.open(); err != nil {
		return err
	}
	m := regexp.MustCompile(`data-stop-url="([^"]*)" aria-label="Cancel queued run user-hecd"`).FindStringSubmatch(w.rd.page)
	if m == nil {
		return fmt.Errorf("no Cancel button for the queued run")
	}
	if err := w.post(m[1]); err != nil {
		return err
	}
	return w.rd.open("/")
}

func (w *statusWorld) noLongerQueued() error {
	if strings.Contains(w.rd.page, "user-hecd") || strings.Contains(w.rd.page, "status-queued") {
		return fmt.Errorf("the queued run is still listed")
	}
	if len(w.released) != 1 || w.released[0] != "user-hecd" {
		return fmt.Errorf("released %v, want only user-hecd", w.released)
	}
	return nil
}

func (w *statusWorld) dismissLeavesRun() error {
	js, err := os.ReadFile("../internal/adapters/web/static/status.js")
	if err != nil {
		return err
	}
	src := string(js)
	c, f := strings.Index(src, "!window.confirm("), strings.Index(src, "fetch(")
	if c < 0 || f < 0 || c > f || !strings.Contains(src[c:f], "return;") {
		return fmt.Errorf("status.js does not return before posting when the confirmation is dismissed")
	}
	return nil
}

func (w *statusWorld) queuedForTask(id string) error {
	return w.addQueued(id, 3)
}

func (w *statusWorld) emptyState() error {
	if strings.Contains(w.rd.page, `class="row status-row`) || strings.Contains(w.rd.page, "status-head") {
		return fmt.Errorf("table shown with nothing running")
	}
	if !regexp.MustCompile(`class="panel status-empty"[\s\S]*<a class="btn" href="/[^"]*">`).MatchString(w.rd.page) {
		return fmt.Errorf("empty state offers no next action link")
	}
	return nil
}

func (w *statusWorld) noPageScroll() error {
	if !strings.Contains(w.rd.page, `content="width=device-width, initial-scale=1"`) {
		return fmt.Errorf("no device-width viewport")
	}
	// The row grid is wider than a phone; it must sit inside a scrolling panel.
	if err := w.rd.wantDeclared(".rd .panel", "overflow-x", "auto"); err != nil {
		return err
	}
	if err := w.rd.wantDeclared(".rd .panel", "min-width", "0"); err != nil {
		return err
	}
	return w.rd.wantDeclared(".rd-header", "flex-wrap", "wrap")
}

func (w *statusWorld) tableScrollsInPanel() error {
	if !regexp.MustCompile(`class="panel status-running">\s*<div class="row status-row status-head"`).MatchString(w.rd.page) {
		return fmt.Errorf("table rows are not inside the panel")
	}
	if err := w.rd.wantDeclared(".rd .row", "min-width", "var(--row-min, 640px)"); err != nil {
		return err
	}
	return w.rd.wantDeclared(".rd .status-row", "--row-min", "960px")
}

func (w *statusWorld) focusable() error {
	page := w.rd.page
	if n := strings.Count(page, `class="segs" role="img" tabindex="0"`); n == 0 || n != len(w.rows()) {
		return fmt.Errorf("%d progress images are focusable for %d rows", n, len(w.rows()))
	}
	if !strings.Contains(page, `class="pill p-warn" tabindex="0">Retry`) || !strings.Contains(page, `class="pill p-mute" tabindex="0">First attempt`) {
		return fmt.Errorf("attempt pills are not focusable")
	}
	if !strings.Contains(page, `class="pill p-info" tabindex="0">Queued 1`) {
		return fmt.Errorf("queued pill is not focusable")
	}
	// Only the Running section: the Recent panel has its own buttons.
	running := page
	if i := strings.Index(running, `aria-labelledby="running-title"`); i >= 0 {
		running = running[i:]
		if j := strings.Index(running, "</section>"); j >= 0 {
			running = running[:j]
		}
	}
	if strings.Count(running, "<button type=\"button\" class=\"btn\"") != 6 {
		return fmt.Errorf("want 6 Cancel buttons")
	}
	if err := w.rd.wantDeclared(".rd :focus-visible", "outline", "2px solid var(--ac)"); err != nil {
		return err
	}
	for _, r := range w.rd.rules() {
		if strings.HasPrefix(r.selector, ".rd") && regexp.MustCompile(`outline:\s*(none|0)`).MatchString(r.body) {
			return fmt.Errorf("%s removes the focus ring", r.selector)
		}
	}
	return w.rd.wantDeclared(".rd .btn", "min-height", "44px")
}
