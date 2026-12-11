package features_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initSystemPageProjectsScenarios) }

// System page scenarios run the real handler over HTTP on a real daemon (store,
// ClocheServer and orchestration loops over temporary project directories).
// With no browser the size/overflow steps check the served markup and
// stylesheet (the rendered result is measured by
// internal/adapters/web/web-redesign-layout.test.js).
func initSystemPageProjectsScenarios(ctx *godog.ScenarioContext) {
	w := &systemWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.close()
		*w = systemWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	// Background
	ctx.Step(`^a System page daemon "([^"]*)" up 6 days 4 hours with dashboard on "([^"]*)"$`, w.daemon)
	ctx.Step(`^a System page workspace of 16 projects where 5 have work running and 11 are idle$`, w.workspace)

	// Header and table
	ctx.Step(`^the operator opens the System page$`, w.open)
	ctx.Step(`^the System page title is shown with the pill "([^"]*)"$`, w.titleWithPill)
	ctx.Step(`^the System page header line reads "([^"]*)"$`, w.headerLine)
	ctx.Step(`^the System page shows a "([^"]*)" panel with count (\d+)$`, w.panelCount)
	ctx.Step(`^the panel hint reads "([^"]*)"$`, w.panelHint)
	ctx.Step(`^the System page columns are "([^"]*)"$`, w.columns)
	ctx.Step(`^the System page row for "([^"]*)" shows loop "([^"]*)", right now "([^"]*)", concurrency "([^"]*)", tracker "([^"]*)"$`, w.rowShows)

	// Collapse
	ctx.Step(`^the System page shows (\d+) project rows$`, w.visibleRows)
	ctx.Step(`^a "([^"]*)" button is present with aria-expanded "([^"]*)"$`, w.idleButton)
	ctx.Step(`^the operator activates "([^"]*)"$`, w.activateIdle)
	ctx.Step(`^the button has aria-expanded "([^"]*)"$`, w.expandedIs)

	// Toggle
	ctx.Step(`^the System page loop for "([^"]*)" is (Running|Stopped)$`, w.loopIs)
	ctx.Step(`^the operator activates "([^"]*)" for "([^"]*)"$`, w.activateLoop)
	ctx.Step(`^the System page loop pill for "([^"]*)" reads "([^"]*)"$`, w.pillReads)
	ctx.Step(`^the button for "([^"]*)" reads "([^"]*)"$`, w.buttonReads)

	// Accessibility and layout
	ctx.Step(`^every loop button is at least 44px tall and keyboard focusable$`, w.buttonsAccessible)
	ctx.Step(`^each loop button's aria-label names its project$`, w.labelsNameProjects)
	ctx.Step(`^the operator opens the System page at widths 375, 768 and 1440 pixels$`, w.open)
	ctx.Step(`^the page has no horizontal overflow$`, w.noOverflow)
	ctx.Step(`^the Projects table scrolls inside its panel$`, w.tableScrollsInPanel)

	// Real loop control
	ctx.Step(`^the System page project "([^"]*)" has a task running and another ready$`, w.runningAndReady)
	ctx.Step(`^the running task keeps running to completion$`, w.runningTaskCompletes)
	ctx.Step(`^the ready task is not picked up$`, w.readyNotPickedUp)
	ctx.Step(`^the System page loop for "([^"]*)" is Stopped with a ready task$`, w.stoppedWithReadyTask)
	ctx.Step(`^the ready task is picked up$`, w.readyPickedUp)

	// Live data and empty state
	ctx.Step(`^a System page daemon with real projects "([^"]*)" \(([^,]*), (\d+) workflows\) and "([^"]*)" \(([^,]*), (\d+) workflows\)$`, w.realProjects)
	ctx.Step(`^the System page lists exactly "([^"]*)" and "([^"]*)" with their tracker and workflow counts$`, w.listsExactly)
	ctx.Step(`^a System page daemon with no registered projects$`, w.noProjects)
	ctx.Step(`^the System page shows an empty state with a next action to add a project$`, w.emptyState)
}

// systemWorld is one scenario's daemon and the page last fetched.
type systemWorld struct {
	d      *systemtest.Daemon
	server *httptest.Server
	page   string
	css    string
	idle   bool
	// the tasks of the loop-control scenarios
	runningTask, readyTask, project string
	// the projects of the live-data scenario, by name
	want map[string]systemExpected
}

type systemExpected struct {
	tracker   string
	workflows int
}

// Tasks of the sample workspace: cloche runs five at once and has a sixth ready.
var systemClocheTasks = []string{"cl-1", "cl-2", "cl-3", "cl-4", "cl-5", "cl-6"}

const systemWeaveTask = "wv-1"

func (w *systemWorld) close() {
	if w.server != nil {
		w.server.Close()
		w.server = nil
	}
	if w.d != nil {
		w.d.Close()
		w.d = nil
	}
}

// start serves a new daemon with no projects.
func (w *systemWorld) start(version, addr string) error {
	w.close()
	var err error
	w.d, err = systemtest.New(web.DaemonInfo{Version: version, StartedAt: time.Now().Add(-(6*24 + 4) * time.Hour), Addr: addr})
	if err != nil {
		return err
	}
	w.server = httptest.NewServer(w.d.Handler)
	w.css, err = w.get("/static/style.css")
	return err
}

func (w *systemWorld) daemon(version, addr string) error { return w.start(version, addr) }

// workspace adds 16 projects: cloche with a live loop, four more with a run in
// progress and eleven idle, weave among them.
func (w *systemWorld) workspace() error {
	projects := []systemtest.Project{{Name: "cloche", Concurrency: 5, Tasks: systemClocheTasks}}
	for _, name := range []string{"saga", "lantern", "quill", "ember", "atlas", "borealis", "cinder", "delta", "fjord", "grove", "harbor", "isle", "juniper", "kestrel"} {
		projects = append(projects, systemtest.Project{Name: name})
	}
	projects = append(projects, systemtest.Project{Name: "weave", Tasks: []string{systemWeaveTask}})
	for _, p := range projects {
		if err := w.d.AddProject(p); err != nil {
			return err
		}
	}
	for _, name := range []string{"saga", "lantern", "quill", "ember"} {
		if err := w.d.AddRun(name, domain.RunStateRunning); err != nil {
			return err
		}
	}
	if err := w.d.StartLoop("cloche"); err != nil {
		return err
	}
	return systemtest.Wait("cloche to show 5 running · 1 queued", func() (bool, error) {
		page, err := w.get("/system")
		return strings.Contains(page, ">5 running · 1 queued</span>"), err
	})
}

func (w *systemWorld) get(path string) (string, error) {
	resp, err := http.Get(w.server.URL + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: %s", path, resp.Status)
	}
	return string(b), nil
}

func (w *systemWorld) reload() error {
	path := "/system"
	if w.idle {
		path += "?idle=1"
	}
	var err error
	w.page, err = w.get(path)
	return err
}

func (w *systemWorld) open() error { w.idle = false; return w.reload() }

func (w *systemWorld) titleWithPill(pill string) error {
	if !strings.Contains(w.page, "<h1>System</h1>") || !strings.Contains(w.page, ">"+pill+"</span>") {
		return fmt.Errorf("no System title with pill %q", pill)
	}
	return nil
}

func (w *systemWorld) headerLine(line string) error {
	return w.contains(">"+line+"</span>", "header line "+line)
}

func (w *systemWorld) contains(sub, what string) error {
	if !strings.Contains(w.page, sub) {
		return fmt.Errorf("page has no %s", what)
	}
	return nil
}

func (w *systemWorld) panelCount(name string, n int) error {
	return w.contains(fmt.Sprintf(`%s <span class="mono" id="sys-count">%d</span>`, name, n), fmt.Sprintf("%s panel with count %d", name, n))
}

func (w *systemWorld) panelHint(hint string) error { return w.contains(hint, "hint "+hint) }

func (w *systemWorld) columns(list string) error {
	var got []string
	for _, m := range regexp.MustCompile(`role="columnheader"[^>]*>([^<]+)<`).FindAllStringSubmatch(w.projectsPanel(), -1) {
		got = append(got, m[1])
	}
	if strings.Join(got, ", ") != list {
		return fmt.Errorf("columns are %q, want %q", strings.Join(got, ", "), list)
	}
	return nil
}

// projectsPanel is the page up to the sections below Projects, which have
// tables and hidden rows of their own.
func (w *systemWorld) projectsPanel() string {
	panel, _, _ := strings.Cut(w.page, `id="retained"`)
	return panel
}

// rowHTML returns the markup of a project's row.
func (w *systemWorld) rowHTML(name string) (string, error) {
	re := regexp.MustCompile(`(?s)<div class="row sys-cols sys-project"[^>]*data-slug="` + regexp.QuoteMeta(name) + `".*?\n                </div>`)
	m := re.FindString(w.page)
	if m == "" {
		return "", fmt.Errorf("no row for %q", name)
	}
	return m, nil
}

func (w *systemWorld) rowShows(name, loop, right, conc, tracker string) error {
	row, err := w.rowHTML(name)
	if err != nil {
		return err
	}
	for _, want := range []string{">" + loop + "</span>", ">" + right + "</span>", ">" + conc + "</span>", ">" + tracker + "</span>"} {
		if !strings.Contains(row, want) {
			return fmt.Errorf("row %s lacks %q", name, want)
		}
	}
	return nil
}

func (w *systemWorld) visibleRows(n int) error {
	total := strings.Count(w.page, `class="row sys-cols sys-project"`)
	got := total - strings.Count(w.projectsPanel(), ` hidden>`)
	if got != n {
		return fmt.Errorf("%d visible project rows, want %d", got, n)
	}
	return nil
}

func (w *systemWorld) idleButton(label, expanded string) error {
	if !strings.Contains(w.page, `aria-expanded="`+expanded+`"`) || !strings.Contains(w.page, ">"+label+"</button>") {
		return fmt.Errorf("no %q button with aria-expanded=%s", label, expanded)
	}
	return nil
}

// activateIdle submits the idle toggle's no-JavaScript form (GET /system?idle=...).
func (w *systemWorld) activateIdle(label string) error {
	if !strings.Contains(w.page, ">"+label+"</button>") {
		return fmt.Errorf("no %q button", label)
	}
	w.idle = !w.idle
	return w.reload()
}

func (w *systemWorld) expandedIs(v string) error {
	return w.contains(`aria-expanded="`+v+`"`, "aria-expanded "+v)
}

func (w *systemWorld) loopIs(name, state string) error {
	w.idle = true
	if err := w.reload(); err != nil {
		return err
	}
	return w.pillReads(name, state)
}

func (w *systemWorld) activateLoop(label, name string) error {
	row, err := w.rowHTML(name)
	if err != nil {
		return err
	}
	if !strings.Contains(row, "<span data-loop-label>"+label+"</span>") {
		return fmt.Errorf("%s has no %q button", name, label)
	}
	action := "stop"
	if label == "Start loop" {
		action = "start"
	}
	resp, err := http.PostForm(w.server.URL+"/system/projects/"+name+"/loop", url.Values{"action": {action}})
	if err != nil {
		return err
	}
	resp.Body.Close()
	return w.reload()
}

func (w *systemWorld) pillReads(name, text string) error {
	row, err := w.rowHTML(name)
	if err != nil {
		return err
	}
	if !strings.Contains(row, "data-loop-pill>"+text+"</span>") {
		return fmt.Errorf("pill for %s does not read %q", name, text)
	}
	return nil
}

func (w *systemWorld) buttonReads(name, text string) error {
	row, err := w.rowHTML(name)
	if err != nil {
		return err
	}
	if !strings.Contains(row, "<span data-loop-label>"+text+"</span>") {
		return fmt.Errorf("button for %s does not read %q", name, text)
	}
	return nil
}

func (w *systemWorld) buttonsAccessible() error {
	if !strings.Contains(w.page, `<button type="submit" class="btn" data-loop-button`) {
		return fmt.Errorf("loop buttons are not <button class=btn> elements")
	}
	if strings.Contains(w.page, `data-loop-button tabindex="-1"`) {
		return fmt.Errorf("a loop button is removed from the tab order")
	}
	if !regexp.MustCompile(`(?s)\.rd \.btn,\s*\.rd \.lnk \{[^}]*min-height: 44px`).MatchString(w.css) {
		return fmt.Errorf(".rd .btn is not at least 44px tall")
	}
	if !strings.Contains(w.css, ".rd :focus-visible") {
		return fmt.Errorf("no focus ring rule")
	}
	return nil
}

func (w *systemWorld) noOverflow() error {
	// The page never widens: only the panel scrolls, and the Projects table
	// sets a minimum row width instead of the page growing.
	if !regexp.MustCompile(`(?s)\.rd \.panel \{[^}]*overflow-x: auto`).MatchString(w.css) {
		return fmt.Errorf("panels do not scroll their own content")
	}
	return nil
}

func (w *systemWorld) tableScrollsInPanel() error {
	if !strings.Contains(w.page, `<section class="panel"`) || !strings.Contains(w.css, "--row-min: 920px") {
		return fmt.Errorf("the Projects table is not a min-width table inside a scrolling panel")
	}
	return nil
}

func (w *systemWorld) labelsNameProjects() error {
	rows := regexp.MustCompile(`data-slug="([^"]+)"`).FindAllStringSubmatch(w.page, -1)
	if len(rows) != 16 {
		return fmt.Errorf("%d rows, want 16", len(rows))
	}
	for _, m := range rows {
		row, err := w.rowHTML(m[1])
		if err != nil {
			return err
		}
		if !regexp.MustCompile(`aria-label="(Stop|Start) loop for ` + regexp.QuoteMeta(m[1]) + `"`).MatchString(row) {
			return fmt.Errorf("the button of %s does not name it", m[1])
		}
	}
	return nil
}

func (w *systemWorld) runningAndReady(name string) error {
	w.project, w.runningTask, w.readyTask = name, systemClocheTasks[0], systemClocheTasks[5]
	if err := w.d.WaitAttempt(w.runningTask, domain.AttemptResultRunning); err != nil {
		return err
	}
	if err := w.readyNotPickedUpNow(); err != nil {
		return err
	}
	return w.open()
}

func (w *systemWorld) runningTaskCompletes() error {
	if err := w.d.WaitAttempt(w.runningTask, domain.AttemptResultRunning); err != nil {
		return fmt.Errorf("stopping the loop ended the running task: %w", err)
	}
	if err := w.d.Release(w.project); err != nil {
		return err
	}
	return w.d.WaitAttempt(w.runningTask, domain.AttemptResultSucceeded)
}

func (w *systemWorld) readyNotPickedUpNow() error {
	picked, err := w.d.Attempted(w.readyTask)
	if err == nil && picked {
		err = fmt.Errorf("task %s was picked up", w.readyTask)
	}
	return err
}

// readyNotPickedUp gives a still-running loop time to fill the freed slot.
func (w *systemWorld) readyNotPickedUp() error {
	time.Sleep(500 * time.Millisecond)
	return w.readyNotPickedUpNow()
}

func (w *systemWorld) stoppedWithReadyTask(name string) error {
	w.project, w.readyTask = name, systemWeaveTask
	if err := w.loopIs(name, "Stopped"); err != nil {
		return err
	}
	return w.readyNotPickedUpNow()
}

func (w *systemWorld) readyPickedUp() error {
	return systemtest.Wait("task "+w.readyTask+" to be picked up", func() (bool, error) { return w.d.Attempted(w.readyTask) })
}

func (w *systemWorld) realProjects(a, aTracker string, aWorkflows int, b, bTracker string, bWorkflows int) error {
	if err := w.start("v3.21.0", "localhost:8080"); err != nil {
		return err
	}
	modules := map[string]string{"beads": "beads-tasks", "GitHub Issues": "github-tasks"}
	w.want = map[string]systemExpected{a: {aTracker, aWorkflows}, b: {bTracker, bWorkflows}}
	for name, p := range w.want {
		if err := w.d.AddProject(systemtest.Project{Name: name, Tracker: modules[p.tracker], Workflows: p.workflows}); err != nil {
			return err
		}
	}
	return nil
}

func (w *systemWorld) listsExactly(a, b string) error {
	if n := strings.Count(w.page, `class="row sys-cols sys-project"`); n != 2 {
		return fmt.Errorf("%d project rows, want 2", n)
	}
	for _, name := range []string{a, b} {
		row, err := w.rowHTML(name)
		if err != nil {
			return err
		}
		want := w.want[name]
		for _, cell := range []string{">" + want.tracker + "</span>", fmt.Sprintf(`class="num">%d</span>`, want.workflows)} {
			if !strings.Contains(row, cell) {
				return fmt.Errorf("row %s lacks %q", name, cell)
			}
		}
	}
	return nil
}

func (w *systemWorld) noProjects() error { return w.start("v3.21.0", "localhost:8080") }

func (w *systemWorld) emptyState() error {
	if err := w.contains("No projects yet.", "empty state"); err != nil {
		return err
	}
	return w.contains("<code>cloche init</code>", "next action to add a project")
}
