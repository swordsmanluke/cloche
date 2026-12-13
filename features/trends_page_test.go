package features_test

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// Step definitions for trends_page.feature. The L1 steps drive the real web
// handler on its built-in sample data (no browser here: they check the served
// markup and stylesheet, and press pickers by submitting the form the markup
// describes; web-redesign-layout.test.js measures rendering). The L2 steps (real
// run history) seed a temporary git project and a store of finished runs.

func init() { registerScenarios(initTrendsPageScenarios) }

func initTrendsPageScenarios(ctx *godog.ScenarioContext) {
	w := &trendsWorld{}
	activeTrends = w
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = trendsWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.rd.close()
		if w.dir != "" {
			os.RemoveAll(w.dir)
		}
		return c, nil
	})

	// L1: sample-data surface.
	ctx.Step(`^the web dashboard has no run history$`, w.noHistory)
	ctx.Step(`^the user opens the Trends page$`, func() error { return w.rd.open("/trends") })
	ctx.Step(`^the user opens the Trends page at 375 pixels wide$`, func() error { return w.rd.open("/trends") })
	ctx.Step(`^the page shows a "([^"]*)" pill$`, w.showsPill)
	ctx.Step(`^the KPI card "([^"]*)" shows "([^"]*)" with "([^"]*)"$`, w.kpiShows)
	ctx.Step(`^the period pickers 7, 30 and 90 days are pressable toggles at least 44px tall$`, w.periodTogglesTall)
	ctx.Step(`^the user picks the "([^"]*)" period$`, w.pick)
	ctx.Step(`^the user picks the workflow "([^"]*)"$`, w.pick)
	ctx.Step(`^the address query includes the 7 day period$`, func() error { return w.queryHas("days", "7") })
	ctx.Step(`^the address query includes the workflow "([^"]*)"$`, func(v string) error { return w.queryHas("workflow", v) })
	ctx.Step(`^the KPI comparison lines say "([^"]*)"$`, w.comparisonSays)
	ctx.Step(`^"([^"]*)" is the pressed period toggle$`, w.pressedIs)
	ctx.Step(`^a Project picker and a Workflow picker are shown$`, w.projectAndWorkflowPickers)
	ctx.Step(`^the "([^"]*)" workflow picker is shown as selected$`, w.pressedIs)
	ctx.Step(`^the pass rate by day chart is an image with a text label that states the trend$`, w.chartLabelled)
	ctx.Step(`^the chart's vertical axis runs from 0 to 100 percent$`, w.axisZeroTo100)
	ctx.Step(`^the chart has a dashed marker labelled "([^"]*)"$`, w.dashedMarker)
	ctx.Step(`^the change table has columns "([^"]*)", "([^"]*)", "([^"]*)", "([^"]*)" and "([^"]*)"$`, w.tableColumns)
	ctx.Step(`^a change row shows revisions "([^"]*)", pass rate "([^"]*)" with verdict "([^"]*)", attempts "([^"]*)" and "([^"]*)" tasks compared$`, w.changeRow)
	ctx.Step(`^a change row shows the verdict "([^"]*)"$`, w.verdictShown)
	ctx.Step(`^the page does not scroll horizontally$`, w.noPageScroll)
	ctx.Step(`^the change table scrolls inside its own panel$`, w.tableScrolls)

	// L2: real run history.
	ctx.Step(`^the project has finished runs over the last 30 days$`, w.finishedRuns)
	ctx.Step(`^the prompt "([^"]*)" was edited 10 days ago$`, w.promptEdited)
	ctx.Step(`^the page does not show the "([^"]*)" pill$`, w.noPill)
	ctx.Step(`^the KPI card "([^"]*)" shows "([^"]*)"$`, w.kpiValue)
	ctx.Step(`^the KPI cards show values computed from those runs$`, w.kpisComputed)
	ctx.Step(`^the change table lists that edit with pass rate before and after$`, w.changeListed)
	ctx.Step(`^the project has finished runs in the period but none passed$`, w.noPasses)
	ctx.Step(`^the KPI cards "([^"]*)" and "([^"]*)" show a dash$`, w.cardsShowDash)
	ctx.Step(`^no KPI card shows "NaN" or "Infinity"$`, w.noNaN)
	ctx.Step(`^the page offers a next action for getting real data$`, w.offersNextAction)
}

// activeTrends is the Trends world, for the steps of trends_lower_sections_test.go.
var activeTrends *trendsWorld

// trendsWorld is one scenario's dashboard and the Trends page it last opened.
type trendsWorld struct {
	rd  webRedesignWorld
	dir string // the temporary project directory of the L2 scenarios
}

func (w *trendsWorld) noHistory() error {
	if _, err := w.rd.openStore(); err != nil {
		return err
	}
	return w.rd.startServer()
}

// text is the served page as a reader sees it: entities decoded.
func (w *trendsWorld) text() string { return html.UnescapeString(w.rd.page) }

func (w *trendsWorld) showsPill(label string) error {
	if !strings.Contains(w.rd.page, `class="pill p-warn" tabindex="0" title="These numbers are examples, not your runs.">`+label+`</span>`) {
		return fmt.Errorf("no %q pill on %s", label, w.rd.path)
	}
	return nil
}

var trendsCardRe = regexp.MustCompile(`(?s)<article class="kpi" data-kpi="([^"]*)">(.*?)</article>`)

func (w *trendsWorld) kpiShows(label, value, compare string) error {
	for _, m := range trendsCardRe.FindAllStringSubmatch(w.text(), -1) {
		if m[1] != label {
			continue
		}
		if !strings.Contains(m[2], `<p class="kpi-value">`+value+`</p>`) {
			return fmt.Errorf("card %q does not show value %q: %s", label, value, m[2])
		}
		if !strings.Contains(m[2], compare) {
			return fmt.Errorf("card %q does not say %q: %s", label, compare, m[2])
		}
		return nil
	}
	return fmt.Errorf("no KPI card %q", label)
}

var (
	trendsFormRe   = regexp.MustCompile(`(?s)<form class="picker"[^>]*aria-label="([^"]*)">(.*?)</form>`)
	trendsButtonRe = regexp.MustCompile(`<button type="submit" class="btn"([^>]*)aria-pressed="(true|false)">([^<]*)</button>`)
	trendsHiddenRe = regexp.MustCompile(`<input type="hidden" name="([^"]*)" value="([^"]*)">`)
	trendsAttrRe   = regexp.MustCompile(`(name|value)="([^"]*)"`)
)

func (w *trendsWorld) periodTogglesTall() error {
	if err := w.rd.wantDeclared(".rd .btn", "min-height", "44px"); err != nil {
		return err
	}
	for _, m := range trendsFormRe.FindAllStringSubmatch(w.rd.page, -1) {
		if m[1] != "Period" {
			continue
		}
		var labels []string
		for _, b := range trendsButtonRe.FindAllStringSubmatch(m[2], -1) {
			labels = append(labels, b[3])
		}
		if strings.Join(labels, ",") != "7 days,30 days,90 days" {
			return fmt.Errorf("period toggles are %v", labels)
		}
		return nil
	}
	return fmt.Errorf("no Period picker")
}

// pick presses the picker button with this label the way a browser would:
// submit its form with the hidden inputs and the button's own name and value.
func (w *trendsWorld) pick(label string) error {
	for _, f := range trendsFormRe.FindAllStringSubmatch(w.rd.page, -1) {
		for _, b := range trendsButtonRe.FindAllStringSubmatch(f[2], -1) {
			if b[3] != label {
				continue
			}
			q := url.Values{}
			for _, h := range trendsHiddenRe.FindAllStringSubmatch(f[2], -1) {
				q.Set(h[1], h[2])
			}
			attrs := map[string]string{}
			for _, a := range trendsAttrRe.FindAllStringSubmatch(b[1], -1) {
				attrs[a[1]] = a[2]
			}
			if attrs["name"] != "" {
				q.Set(attrs["name"], attrs["value"])
			}
			return w.rd.open("/trends?" + q.Encode())
		}
	}
	return fmt.Errorf("no picker button %q", label)
}

func (w *trendsWorld) queryHas(key, want string) error {
	u, err := url.Parse(w.rd.path)
	if err != nil {
		return err
	}
	if got := u.Query().Get(key); got != want {
		return fmt.Errorf("address %s has %s=%q, want %q", w.rd.path, key, got, want)
	}
	return nil
}

func (w *trendsWorld) comparisonSays(want string) error {
	if !strings.Contains(w.text(), want) {
		return fmt.Errorf("no comparison line says %q", want)
	}
	return nil
}

func (w *trendsWorld) pressedIs(label string) error {
	for _, b := range trendsButtonRe.FindAllStringSubmatch(w.rd.page, -1) {
		if b[3] == label {
			if b[2] != "true" {
				return fmt.Errorf("%q is not pressed", label)
			}
			return nil
		}
	}
	return fmt.Errorf("no toggle %q", label)
}

func (w *trendsWorld) projectAndWorkflowPickers() error {
	got := map[string]bool{}
	for _, m := range trendsFormRe.FindAllStringSubmatch(w.rd.page, -1) {
		got[m[1]] = true
	}
	if !got["Project"] || !got["Workflow"] {
		return fmt.Errorf("pickers shown: %v", got)
	}
	return nil
}

var trendsSVGRe = regexp.MustCompile(`<svg[^>]*role="img"[^>]*aria-label="([^"]*)"`)

func (w *trendsWorld) chartLabelled() error {
	m := trendsSVGRe.FindStringSubmatch(w.text())
	if m == nil {
		return fmt.Errorf("the chart is not an image with an aria-label")
	}
	if !regexp.MustCompile(`: (rose from|fell from|stayed near) \d+%`).MatchString(m[1]) {
		return fmt.Errorf("chart label does not state the trend: %q", m[1])
	}
	return nil
}

func (w *trendsWorld) axisZeroTo100() error {
	if !strings.Contains(w.rd.page, ">0%</text>") || !strings.Contains(w.rd.page, ">100%</text>") {
		return fmt.Errorf("the chart has no 0%% and 100%% axis labels")
	}
	return nil
}

func (w *trendsWorld) dashedMarker(label string) error {
	re := regexp.MustCompile(`<line class="marker" data-marker="` + regexp.QuoteMeta(label) + `"[^>]*stroke-dasharray="[^"]+"`)
	if !re.MatchString(w.text()) {
		return fmt.Errorf("no dashed marker %q", label)
	}
	// The name is in the legend under the graph (event names no longer sit on the graph).
	if !strings.Contains(w.text(), `<span class="marker-name">`+label+`</span>`) {
		return fmt.Errorf("marker %q has no visible label", label)
	}
	return nil
}

func (w *trendsWorld) tableColumns(c1, c2, c3, c4, c5 string) error {
	cols := []string{c1, c2, c3, c4, c5}
	m := regexp.MustCompile(`(?s)<div class="row trends-row trends-head" role="row">(.*?)</div>`).FindStringSubmatch(w.text())
	if m == nil {
		return fmt.Errorf("no change table header")
	}
	var got []string
	for _, c := range regexp.MustCompile(`<span role="columnheader"[^>]*>([^<]*)</span>`).FindAllStringSubmatch(m[1], -1) {
		got = append(got, c[1])
	}
	if strings.Join(got, "|") != strings.Join(cols, "|") {
		return fmt.Errorf("columns are %v, want %v", got, cols)
	}
	return nil
}

var trendsRowRe = regexp.MustCompile(`(?s)<div class="row trends-row" role="row">(.*?)</div>`)

func (w *trendsWorld) changeRow(revs, pass, verdict, attempts, tasks string) error {
	for _, m := range trendsRowRe.FindAllStringSubmatch(w.text(), -1) {
		if strings.Contains(m[1], revs) && strings.Contains(m[1], pass) &&
			strings.Contains(m[1], ">"+verdict+"</span>") && strings.Contains(m[1], attempts) &&
			strings.Contains(m[1], ">"+tasks+"</span>") {
			return nil
		}
	}
	return fmt.Errorf("no change row with %s, %s %s, %s, %s in %q", revs, pass, verdict, attempts, tasks, w.text()[strings.Index(w.text(), "changes-title"):])
}

func (w *trendsWorld) verdictShown(verdict string) error {
	for _, m := range trendsRowRe.FindAllStringSubmatch(w.text(), -1) {
		if strings.Contains(m[1], ">"+verdict+"</span>") {
			return nil
		}
	}
	return fmt.Errorf("no change row with verdict %q", verdict)
}

func (w *trendsWorld) noPageScroll() error {
	// "the page does not scroll horizontally" is shared with needs_attention_panel.feature,
	// whose world holds the page when this one has none.
	if w.rd.page == "" && activeRunPage != nil && activeRunPage.page != "" {
		return activeRunPage.noHorizontalScroll()
	}
	if w.rd.page == "" && activeNeedsAttention != nil && activeNeedsAttention.page != "" {
		return activeNeedsAttention.noHorizontalScroll()
	}
	if w.rd.page == "" && activeTaskPage != nil && activeTaskPage.rd.page != "" {
		return activeTaskPage.noHorizontalScroll()
	}
	if !strings.Contains(w.rd.page, `content="width=device-width, initial-scale=1"`) {
		return fmt.Errorf("no device-width viewport")
	}
	for _, d := range [][3]string{
		{".rd .panel", "overflow-x", "auto"},
		{".rd .panel", "min-width", "0"},
		{".rd-header", "flex-wrap", "wrap"},
		{".rd .trends-pickers", "flex-wrap", "wrap"},
		{".rd .kpi", "min-width", "0"},
	} {
		if err := w.rd.wantDeclared(d[0], d[1], d[2]); err != nil {
			return err
		}
	}
	return nil
}

func (w *trendsWorld) tableScrolls() error {
	if !regexp.MustCompile(`class="panel trends-changes"[^>]*>\s*<div class="row trends-row trends-head"`).MatchString(w.rd.page) {
		return fmt.Errorf("change rows are not inside the panel")
	}
	if err := w.rd.wantDeclared(".rd .row", "min-width", "var(--row-min, 640px)"); err != nil {
		return err
	}
	if err := w.rd.wantDeclared(".rd .trends-row", "--row-min", "760px"); err != nil {
		return err
	}
	// The chart sits in a scrolling panel too.
	return w.rd.wantDeclared(".rd .trends-svg", "min-width", "35rem")
}

// ---- L2: real run history ----

// seedRun stores a finished run that ended daysAgo days ago.
func (w *trendsWorld) seedRun(id, task string, state domain.RunState, daysAgo int) error {
	store, err := w.rd.openStore()
	if err != nil {
		return err
	}
	r := domain.NewRun(id, "develop")
	r.ProjectDir, r.TaskID, r.State = w.dir, task, state
	r.CompletedAt = time.Now().AddDate(0, 0, -daysAgo)
	r.StartedAt = r.CompletedAt.Add(-5 * time.Minute)
	return store.CreateRun(context.Background(), r)
}

// finishedRuns: three runs 11 to 13 days ago (one passes) and three 6 to 8
// days ago (all pass), so 4 of 6 pass in the period.
func (w *trendsWorld) finishedRuns() error {
	dir, err := os.MkdirTemp("", "trends-project-")
	if err != nil {
		return err
	}
	w.dir = dir
	for i, d := range []int{13, 12, 11} {
		st := domain.RunStateFailed
		if i == 0 {
			st = domain.RunStateSucceeded
		}
		if err := w.seedRun(fmt.Sprintf("before-%d", i), fmt.Sprintf("B-%d", i), st, d); err != nil {
			return err
		}
	}
	for i, d := range []int{8, 7, 6} {
		if err := w.seedRun(fmt.Sprintf("after-%d", i), fmt.Sprintf("A-%d", i), domain.RunStateSucceeded, d); err != nil {
			return err
		}
	}
	return nil
}

func (w *trendsWorld) git(env []string, args ...string) error {
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = w.dir
	cmd.Env = append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %v: %v: %s", args, err, out)
	}
	return nil
}

// promptEdited commits the prompt twice, the second time 10 days ago, in the
// project the develop workflow lives in.
func (w *trendsWorld) promptEdited(name string) error {
	if err := os.MkdirAll(filepath.Join(w.dir, ".cloche", "prompts"), 0o755); err != nil {
		return err
	}
	wf := "workflow develop {\n  step implement {\n    prompt = file(\".cloche/prompts/" + name + "\")\n    results = [success, fail]\n  }\n}\n"
	if err := os.WriteFile(filepath.Join(w.dir, ".cloche", "develop.cloche"), []byte(wf), 0o644); err != nil {
		return err
	}
	if err := w.git(nil, "init", "-q"); err != nil {
		return err
	}
	for i, daysAgo := range []int{30, 10} {
		if err := os.WriteFile(filepath.Join(w.dir, ".cloche", "prompts", name), []byte(fmt.Sprintf("version %d\n", i)), 0o644); err != nil {
			return err
		}
		date := time.Now().UTC().AddDate(0, 0, -daysAgo).Format("2006-01-02") + "T12:00:00+0000"
		env := []string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}
		if err := w.git(nil, "add", "-A"); err != nil {
			return err
		}
		if err := w.git(env, "commit", "-q", "-m", fmt.Sprintf("edit %d", i)); err != nil {
			return err
		}
	}
	return w.rd.startServer()
}

func (w *trendsWorld) noPasses() error {
	dir, err := os.MkdirTemp("", "trends-project-")
	if err != nil {
		return err
	}
	w.dir = dir
	for i, d := range []int{1, 2, 3} {
		if err := w.seedRun(fmt.Sprintf("fail-%d", i), fmt.Sprintf("F-%d", i), domain.RunStateFailed, d); err != nil {
			return err
		}
	}
	return w.rd.startServer()
}

func (w *trendsWorld) noPill(label string) error {
	if strings.Contains(w.text(), ">"+label+"</span>") {
		return fmt.Errorf("the %q pill is shown", label)
	}
	return nil
}

func (w *trendsWorld) kpiValue(label, value string) error {
	for _, m := range trendsCardRe.FindAllStringSubmatch(w.text(), -1) {
		if m[1] == label {
			if !strings.Contains(m[2], `<p class="kpi-value">`+value+`</p>`) {
				return fmt.Errorf("card %q does not show %q: %s", label, value, m[2])
			}
			return nil
		}
	}
	return fmt.Errorf("no KPI card %q", label)
}

// kpisComputed: 4 of the 6 runs passed, each run took 5 minutes.
func (w *trendsWorld) kpisComputed() error {
	if err := w.kpiValue("Pass rate", "67%"); err != nil {
		return err
	}
	return w.kpiValue("Median task duration", "5m 00s")
}

func (w *trendsWorld) changeListed() error {
	// Before the edit 1 of 3 passed; after it 3 of 3.
	return w.changeRow("->", "33% -> 100%", "better", "1.0 -> 1.0", "3 and 3")
}

func (w *trendsWorld) cardsShowDash(a, b string) error {
	for _, l := range []string{a, b} {
		if err := w.kpiValue(l, "—"); err != nil {
			return err
		}
	}
	return nil
}

func (w *trendsWorld) noNaN() error {
	for _, bad := range []string{"NaN", "Inf"} {
		if strings.Contains(w.text(), bad) {
			return fmt.Errorf("the page shows %q", bad)
		}
	}
	return nil
}

func (w *trendsWorld) offersNextAction() error {
	if !strings.Contains(w.text(), `<a class="lnk" href="/system">`) {
		return fmt.Errorf("no next action link next to the sample data note")
	}
	return nil
}
