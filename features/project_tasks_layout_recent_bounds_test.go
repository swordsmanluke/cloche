package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
)

// Step definitions for project_tasks_layout_recent_bounds.feature. The
// measurements come from project-tasks-layout.test.js itself (it writes them to
// CLOCHE_RECENT_REPORT), so no verdict here is assumed. Scenarios that need a
// real Chromium skip (never pass) without one.

func init() { registerScenarios(initProjectTasksLayoutRecentBoundsScenarios) }

type recentRow struct {
	Name     string  `json:"name"`
	Title    string  `json:"title"`
	Workflow string  `json:"workflow"`
	Right    float64 `json:"right"`
}

type recentState struct {
	Inner       float64     `json:"inner"`
	Rows        []recentRow `json:"rows"`
	TableScroll float64     `json:"tableScroll"`
	TableClient float64     `json:"tableClient"`
}

type layoutReport struct {
	PagesDir   string                 `json:"pagesDir"`
	PagesError string                 `json:"pagesError"`
	Recent     map[string]recentState `json:"recent"`
}

type layoutRun struct {
	out    string
	err    error
	report layoutReport
}

// runLayoutTest runs project-tasks-layout.test.js with extra environment
// variables and returns its output and the Recent measurements it reported.
func runLayoutTest(webDir string, env []string) layoutRun {
	dir, err := os.MkdirTemp("", "recent-report-")
	if err != nil {
		return layoutRun{err: err}
	}
	defer os.RemoveAll(dir)
	reportPath := filepath.Join(dir, "report.json")
	cmd := exec.Command("node", "--test", "project-tasks-layout.test.js")
	cmd.Dir = webDir
	cmd.Env = append(append(os.Environ(), "CLOCHE_RECENT_REPORT="+reportPath), env...)
	out, err := cmd.CombinedOutput()
	r := layoutRun{out: string(out), err: err}
	if b, rerr := os.ReadFile(reportPath); rerr == nil {
		if jerr := json.Unmarshal(b, &r.report); jerr != nil && r.err == nil {
			r.err = fmt.Errorf("reading the Recent report: %w", jerr)
		}
	}
	return r
}

var normalRun *layoutRun

// cachedLayoutRun runs the unmodified layout test once per godog run.
func cachedLayoutRun(webDir string) layoutRun {
	if normalRun == nil {
		r := runLayoutTest(webDir, nil)
		normalRun = &r
	}
	return *normalRun
}

func chromiumAvailable(webDir string) bool {
	probe := exec.Command("node", "-e", `require('playwright').chromium.launch().then(b=>b.close())`)
	probe.Dir = webDir
	return probe.Run() == nil
}

// recentRowsInside is the Go layout feature's verdict on a browser measurement.
func recentRowsInside(rep layoutReport) error {
	if len(rep.Recent) == 0 {
		return fmt.Errorf("the browser test reported no Recent measurement")
	}
	for state, m := range rep.Recent {
		if len(m.Rows) == 0 {
			return fmt.Errorf("%s: no Recent row was measured", state)
		}
		for _, r := range m.Rows {
			if r.Right > m.Inner {
				return fmt.Errorf("%s: Recent row %s right edge %v > innerWidth %v", state, r.Name, r.Right, m.Inner)
			}
		}
		if m.TableScroll > m.TableClient {
			return fmt.Errorf("%s: Recent table scrollWidth %v > clientWidth %v", state, m.TableScroll, m.TableClient)
		}
	}
	return nil
}

// renderTasksPages runs the Go page writer (optionally with a go build
// overlay) into a temp directory it removes before returning.
func renderTasksPages(webDir, overlay string) (map[string]string, error) {
	dir, err := os.MkdirTemp("", "tasks-pages-")
	if err != nil {
		return nil, err
	}
	renderDirs = append(renderDirs, dir)
	defer os.RemoveAll(dir)
	args := []string{"test", "-run", "^TestWriteTasksLayoutPages$", "-count=1"}
	if overlay != "" {
		args = append(args, "-overlay="+overlay)
	}
	cmd := exec.Command("go", append(args, ".")...)
	cmd.Dir = webDir
	cmd.Env = append(os.Environ(), "CLOCHE_TASKS_LAYOUT_DIR="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("rendering pages: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, s := range tasksStates {
		b, err := os.ReadFile(filepath.Join(dir, s+".html"))
		if err != nil {
			return nil, err
		}
		got[s] = string(b)
	}
	return got, nil
}

func initProjectTasksLayoutRecentBoundsScenarios(ctx *godog.ScenarioContext) {
	var (
		webDir    string
		state     string
		extraEnv  []string
		run       layoutRun
		ran       bool
		tmpDirs   []string
		forced    bool
		wasForced bool
	)
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		state, extraEnv, run, ran, tmpDirs, forced = "", nil, layoutRun{}, false, nil, false
		return c, nil
	})
	ctx.After(func(c context.Context, sc *godog.Scenario, err error) (context.Context, error) {
		for _, d := range tmpDirs {
			os.RemoveAll(d)
		}
		return c, nil
	})
	setup := func() error {
		out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
		if err != nil {
			return err
		}
		webDir = filepath.Join(strings.TrimSpace(string(out)), "internal", "adapters", "web")
		return nil
	}
	needChromium := func() error {
		if err := setup(); err != nil {
			return err
		}
		if !chromiumAvailable(webDir) {
			return godog.ErrSkip
		}
		return nil
	}
	open := func(s string) func() error {
		return func() error {
			if err := needChromium(); err != nil {
				return err
			}
			state = s
			return nil
		}
	}
	ctx.Step(`^the Tasks page in the ready state is open in Chromium at 375px$`, open("ready"))
	ctx.Step(`^the Tasks page in the running\-empty state is open in Chromium at 375px$`, open("running-empty"))
	ctx.Step(`^a Recent row is forced wider than the 375px viewport$`, func() error {
		if err := needChromium(); err != nil {
			return err
		}
		forced = true
		extraEnv = append(extraEnv, "CLOCHE_RECENT_FORCE_OVERFLOW=1")
		return nil
	})
	// runIt runs the layout test once for the scenario with its environment.
	runIt := func() error {
		if ran {
			return nil
		}
		if err := setup(); err != nil {
			return err
		}
		if len(extraEnv) == 0 {
			run = cachedLayoutRun(webDir)
		} else {
			run = runLayoutTest(webDir, extraEnv)
		}
		ran, wasForced = true, forced
		return nil
	}
	measured := func() error {
		if err := runIt(); err != nil {
			return err
		}
		if run.err != nil && !forced {
			return fmt.Errorf("the layout test failed:\n%s", run.out)
		}
		return nil
	}
	ctx.Step(`^the layout test measures every Recent row$`, measured)
	ctx.Step(`^the browser layout test has measured the Recent rows$`, func() error {
		if err := needChromium(); err != nil {
			return err
		}
		return measured()
	})
	stateMeasure := func() (recentState, error) {
		m, ok := run.report.Recent[state]
		if !ok {
			return m, fmt.Errorf("no Recent measurement for state %q in the browser test's report", state)
		}
		return m, nil
	}
	ctx.Step(`^each Recent row's right edge is at or left of the window's inner width$`, func() error {
		m, err := stateMeasure()
		if err != nil {
			return err
		}
		if len(m.Rows) == 0 {
			return fmt.Errorf("no Recent row measured")
		}
		for _, r := range m.Rows {
			if r.Right > m.Inner {
				return fmt.Errorf("Recent row %s right edge %v > innerWidth %v", r.Name, r.Right, m.Inner)
			}
		}
		return nil
	})
	ctx.Step(`^the Recent table's scroll width is no larger than its client width$`, func() error {
		m, err := stateMeasure()
		if err != nil {
			return err
		}
		if m.TableScroll > m.TableClient {
			return fmt.Errorf("Recent table scrollWidth %v > clientWidth %v", m.TableScroll, m.TableClient)
		}
		return nil
	})
	ctx.Step(`^at least one Recent row was measured$`, func() error {
		m, err := stateMeasure()
		if err != nil {
			return err
		}
		if len(m.Rows) == 0 {
			return fmt.Errorf("no Recent row measured")
		}
		return nil
	})
	ctx.Step(`^the measured rows include the row with the long unbroken title and the row with the long workflow name$`, func() error {
		m, err := stateMeasure()
		if err != nil {
			return err
		}
		var title, wf bool
		for _, r := range m.Rows {
			if !strings.ContainsAny(r.Title, " \t-") && len(r.Title)*6 > 375 {
				title = true
			}
			w := strings.TrimSpace(r.Workflow)
			if len(w) >= 40 && !strings.ContainsAny(w, " \t") {
				wf = true
			}
		}
		if !title || !wf {
			return fmt.Errorf("measured rows lack the long title (%v) or the long workflow name (%v)", title, wf)
		}
		return nil
	})
	rowNamed := regexp.MustCompile(`Recent row \S+ right edge [\d.]+ > innerWidth 375`)
	ctx.Step(`^the layout test reports a failure naming the overflowing Recent row$`, func() error {
		if run.err == nil {
			return fmt.Errorf("the layout test passed with an overflowing Recent row:\n%s", run.out)
		}
		if !rowNamed.MatchString(run.out) {
			return fmt.Errorf("the failure does not name the overflowing Recent row:\n%s", run.out)
		}
		return nil
	})
	ctx.Step(`^the Go layout feature checks that no Recent row extends past the viewport$`, func() error {
		return recentRowsInside(run.report)
	})
	ctx.Step(`^its verdict is taken from the browser test's measurement and not assumed$`, func() error {
		// Same check on a deliberately overflowing measurement must fail.
		bad := runLayoutTest(webDir, []string{"CLOCHE_RECENT_FORCE_OVERFLOW=1"})
		if recentRowsInside(bad.report) == nil {
			return fmt.Errorf("the Go verdict passed a measurement with an overflowing row")
		}
		if wasForced {
			return nil
		}
		return recentRowsInside(run.report)
	})

	ctx.Step(`^a Chromium browser is available to the layout test$`, needChromium)
	ctx.Step(`^generating the layout pages fails$`, func() error {
		extraEnv = append(extraEnv, "CLOCHE_TASKS_LAYOUT_GO=/nonexistent/go-for-layout-test")
		return nil
	})
	ctx.Step(`^Chromium is not installed$`, func() error {
		if err := setup(); err != nil {
			return err
		}
		empty, err := os.MkdirTemp("", "no-chromium-")
		if err != nil {
			return err
		}
		tmpDirs = append(tmpDirs, empty)
		extraEnv = append(extraEnv, "PLAYWRIGHT_BROWSERS_PATH="+empty)
		return nil
	})
	ctx.Step(`^the layout test runs$`, func() error {
		return runIt()
	})
	skipped := regexp.MustCompile(`# skipped ([1-9]\d*)`)
	ctx.Step(`^the layout test fails and shows the generation error$`, func() error {
		if run.err == nil {
			return fmt.Errorf("the layout test passed although the pages could not be generated:\n%s", run.out)
		}
		if !strings.Contains(run.out, "could not render the pages") {
			return fmt.Errorf("the generation error is not shown:\n%s", run.out)
		}
		return nil
	})
	ctx.Step(`^it is not reported as skipped$`, func() error {
		if skipped.MatchString(run.out) {
			return fmt.Errorf("the layout tests were skipped:\n%s", run.out)
		}
		return nil
	})
	ctx.Step(`^the layout test is reported as skipped$`, func() error {
		if run.err != nil {
			return fmt.Errorf("a missing Chromium must skip, not fail:\n%s", run.out)
		}
		if !skipped.MatchString(run.out) {
			return fmt.Errorf("the layout tests were not reported as skipped:\n%s", run.out)
		}
		return nil
	})

	var tracked string
	ctx.Step(`^the tracked feature files$`, func() error {
		out, err := exec.Command("git", "grep", "-n", "-i", "-E", "fixture drift|drifted", "--", "*.feature").CombinedOutput()
		if err != nil && len(out) > 0 {
			return fmt.Errorf("git grep: %v\n%s", err, out)
		}
		tracked = string(out)
		return nil
	})
	ctx.Step(`^they are searched for the fixture drift scenario$`, func() error {
		var keep []string
		for _, l := range strings.Split(tracked, "\n") {
			// The scenario that records this removal names it; any other match is the old scenario.
			if l != "" && !strings.Contains(l, "project_tasks_layout_recent_bounds.feature") {
				keep = append(keep, l)
			}
		}
		tracked = strings.Join(keep, "\n")
		return nil
	})
	ctx.Step(`^no scenario compares a drift helper against hand\-written inline strings$`, func() error {
		if tracked != "" {
			return fmt.Errorf("a drift scenario is still tracked:\n%s", tracked)
		}
		return nil
	})

	ctx.Step(`^the layout test has generated its pages and rendered its fixtures$`, func() error {
		if err := setup(); err != nil {
			return err
		}
		if _, err := renderTasksPages(webDir, ""); err != nil {
			return err
		}
		return runIt()
	})
	ctx.Step(`^the e2e run finishes$`, func() error {
		if !ran {
			return fmt.Errorf("the layout test was not run")
		}
		return nil
	})
	ctx.Step(`^the generated pages directory no longer exists$`, func() error {
		if run.report.PagesDir == "" {
			return fmt.Errorf("the layout test did not report its pages directory:\n%s", run.out)
		}
		if _, err := os.Stat(run.report.PagesDir); !os.IsNotExist(err) {
			return fmt.Errorf("pages directory %s still exists (%v)", run.report.PagesDir, err)
		}
		return nil
	})
	ctx.Step(`^every directory created while rendering no longer exists$`, func() error {
		if len(renderDirs) == 0 {
			return fmt.Errorf("no render directory was recorded")
		}
		for _, d := range renderDirs {
			if _, err := os.Stat(d); !os.IsNotExist(err) {
				return fmt.Errorf("render directory %s still exists (%v)", d, err)
			}
		}
		return nil
	})
}
