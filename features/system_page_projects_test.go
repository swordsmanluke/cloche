package features_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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

	// Collapse

	// Toggle

	// Accessibility and layout

	// Real loop control

	// Live data and empty state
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

// activateIdle submits the idle toggle's no-JavaScript form (GET /system?idle=...).
func (w *systemWorld) activateIdle(label string) error {
	if !strings.Contains(w.page, ">"+label+"</button>") {
		return fmt.Errorf("no %q button", label)
	}
	w.idle = !w.idle
	return w.reload()
}

func (w *systemWorld) noOverflow() error {
	// The page never widens: only the panel scrolls, and the Projects table
	// sets a minimum row width instead of the page growing.
	if !regexp.MustCompile(`(?s)\.rd \.panel \{[^}]*overflow-x: auto`).MatchString(w.css) {
		return fmt.Errorf("panels do not scroll their own content")
	}
	return nil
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

func (w *systemWorld) emptyState() error {
	if err := w.contains("No projects yet.", "empty state"); err != nil {
		return err
	}
	return w.contains("<code>cloche init</code>", "next action to add a project")
}
