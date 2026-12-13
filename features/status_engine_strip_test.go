package features_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
)

// Step definitions for status_engine_strip.feature. L1 renders the strip on
// sample data (markup, labels, warn state, pickers as query params); L2 feeds
// it from real daemon state and makes the pickers filter and group.

func init() { registerScenarios(initStatusEngineStripScenarios) }

func initStatusEngineStripScenarios(ctx *godog.ScenarioContext) {
	w := &stripWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.close()
		*w = stripWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^2 runs passed and 1 failed today$`, w.passedAndFailedToday)
	ctx.Step(`^a daemon running projects "([^"]*)" and "([^"]*)" with runs in each$`, w.twoProjectsWithRuns)
	ctx.Step(`^a daemon with no runs today, no project loops and no warnings$`, w.quietDaemon)
	ctx.Step(`^a running daemon with 3 project loops running, 1 stopped, and 2 of 5 slots busy$`, w.liveDaemon)
	ctx.Step(`^each engine strip widget takes focus in turn with a visible focus ring$`, w.focusRing)
	ctx.Step(`^every widget in the engine strip is a link$`, w.everyWidgetIsLink)
	ctx.Step(`^no widget shows sample values or broken markup$`, w.noSampleValues)
	ctx.Step(`^the "([^"]*)" widget links to the Trends page$`, w.widgetLinksTo)
	ctx.Step(`^the "([^"]*)" widget label says "([^"]*)"$`, w.widgetLabelSays)
	ctx.Step(`^the CPU and Mem widgets are not$`, w.cpuMemNotWarn)
	ctx.Step(`^the Disk widget is not shown in the warning colour$`, w.diskNotWarn)
	ctx.Step(`^the Disk widget is shown in the warning colour$`, w.diskWarn)
	ctx.Step(`^the Loops widget reads "([^"]*)" and the Slots widget reads "([^"]*)"$`, w.loopsAndSlotsRead)
	ctx.Step(`^the Loops, Slots and Today widgets count only "([^"]*)"$`, w.countsOnlyProject)
	ctx.Step(`^the Status page groups its lists by that option$`, w.pageGroupedByOption)
	ctx.Step(`^the Today widget reads "([^"]*)"$`, w.todayReads)
	ctx.Step(`^the address contains the chosen Project and Group-by values$`, w.addressHasPickerValues)
	ctx.Step(`^the counts agree with "([^"]*)"$`, w.countsAgreeWithList)
	ctx.Step(`^the engine strip sample state of 1 warning, 4 of 5 loops running, 5 of 5 slots busy with 1 queued, 118\.8k tokens an hour, 6 of 8 runs passed today and Disk at 91%$`, w.sampleState)
	ctx.Step(`^the engine strip shows widgets for warnings, Loops, Slots, Burn, Today, Disk, CPU, Mem and the daemon version$`, w.stripShowsWidgets)
	ctx.Step(`^the host Disk usage is 60% and the alert threshold is 90%$`, w.diskAt60)
	ctx.Step(`^the host Disk usage is 91% and the alert threshold is 90%$`, w.diskAt91)
	ctx.Step(`^the page has no horizontal overflow at either width$`, w.noOverflow)
	ctx.Step(`^the strip shows no warnings, 0 loops, 0 of 5 slots busy and 0 runs today$`, w.quietStrip)
	ctx.Step(`^the user opens the Status page$`, w.openStatusPage)
	ctx.Step(`^the user picks a Group-by option in the Status page header$`, w.pickGroupBy)
	ctx.Step(`^the user picks the project "([^"]*)" in the Status page header$`, w.pickProject)
	ctx.Step(`^the user tabs through the Status page$`, w.openStatusPage)
	ctx.Step(`^the user views the Status page at 375px and at 1440px wide$`, w.viewAtWidths)
}

// stripSource is the scenario's fixed EngineStatusSource.
type stripSource struct{ st web.EngineStatus }

func (s stripSource) EngineStatus(context.Context, string) web.EngineStatus { return s.st }

type stripWorld struct {
	st     web.EngineStatus
	live   *liveStrip // set by the "daemon" steps: the strip is then built from real stores
	target string     // path the user opens; "/" by default
	store  *sqlite.Store
	server *httptest.Server
	page   string
	css    string
}

func (w *stripWorld) close() {
	if w.server != nil {
		w.server.Close()
	}
	if w.store != nil {
		w.store.Close()
	}
}

func stripSample() web.EngineStatus {
	return web.EngineStatus{
		Warnings: 1, LoopsRunning: 4, LoopsTotal: 5, SlotsBusy: 5, SlotsTotal: 5, Queued: 1,
		BurnNow: 118800, BurnPerHour: []int{90000, 118800}, TodayPassed: 6, TodayFailed: 2,
		Today: []bool{true, false}, DiskPercent: 91, DiskAlertAbove: 90, CPUPercent: 34, MemPercent: 61,
		Version: "v3.21.0", Projects: []string{"cloche", "weave"},
	}
}

func (w *stripWorld) sampleState() error { w.st = stripSample(); return nil }

func (w *stripWorld) diskAt(pct int) error {
	w.st = stripSample()
	w.st.DiskPercent, w.st.DiskAlertAbove = pct, 90
	return nil
}
func (w *stripWorld) diskAt91() error { return w.diskAt(91) }
func (w *stripWorld) diskAt60() error { return w.diskAt(60) }

func (w *stripWorld) get(path string) (string, error) {
	resp, err := http.Get(w.server.URL + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: %s", path, resp.Status)
	}
	return string(b), nil
}

func (w *stripWorld) openStatus() error {
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store = store
	opts := []web.HandlerOption{web.WithEngineStatusSource(stripSource{w.st})}
	if w.live != nil {
		if opts, err = w.live.options(store); err != nil {
			return err
		}
	}
	h, err := web.NewHandler(store, store, opts...)
	if err != nil {
		return err
	}
	w.server = httptest.NewServer(h)
	if w.target == "" {
		w.target = "/"
	}
	if w.page, err = w.get(w.target); err != nil {
		return err
	}
	w.css, err = w.get("/static/style.css")
	return err
}

type stripLink struct{ class, key, href, label string }

var stripLinkRe = regexp.MustCompile(`<a class="strip-w ([^"]*)" data-widget="([^"]*)" href="([^"]*)" aria-label="([^"]*)"`)

func (w *stripWorld) links() []stripLink {
	var out []stripLink
	for _, m := range stripLinkRe.FindAllStringSubmatch(w.page, -1) {
		out = append(out, stripLink{m[1], m[2], m[3], m[4]})
	}
	return out
}

// widget finds a widget by its display name ("Loops", "Disk", ...).
func (w *stripWorld) widget(name string) (stripLink, error) {
	for _, l := range w.links() {
		if strings.EqualFold(l.key, name) {
			return l, nil
		}
	}
	return stripLink{}, fmt.Errorf("no %q widget in the strip", name)
}

func (l stripLink) warn() bool { return slices.Contains(strings.Fields(l.class), "warn") }

func (w *stripWorld) stripShowsWidgets() error {
	for _, k := range []string{"warnings", "loops", "slots", "burn", "today", "disk", "cpu", "mem", "version"} {
		if _, err := w.widget(k); err != nil {
			return err
		}
	}
	return nil
}

func (w *stripWorld) everyWidgetIsLink() error {
	if len(w.links()) != strings.Count(w.page, `data-widget="`) || len(w.links()) == 0 {
		return fmt.Errorf("a strip widget is not an <a href> link with an aria-label")
	}
	return nil
}

func (w *stripWorld) widgetLabelSays(name, label string) error {
	l, err := w.widget(name)
	if err != nil {
		return err
	}
	if l.label != label {
		return fmt.Errorf("%s label is %q, want %q", name, l.label, label)
	}
	return nil
}

func (w *stripWorld) widgetLinksTo(name string) error {
	l, err := w.widget(name)
	if err != nil {
		return err
	}
	if l.href != "/trends" {
		return fmt.Errorf("%s links to %q, want /trends", name, l.href)
	}
	return nil
}

func (w *stripWorld) diskWarn() error {
	l, err := w.widget("disk")
	if err != nil {
		return err
	}
	if !l.warn() {
		return fmt.Errorf("Disk is not in the warning state: %q", l.class)
	}
	if !regexp.MustCompile(`\.rd \.strip-w\.warn \{[^}]*var\(--warn\)`).MatchString(w.css) {
		return fmt.Errorf("the stylesheet has no warn colour for .strip-w.warn")
	}
	return nil
}

func (w *stripWorld) diskNotWarn() error {
	l, err := w.widget("disk")
	if err != nil {
		return err
	}
	if l.warn() {
		return fmt.Errorf("Disk is in the warning state at %d%%", w.st.DiskPercent)
	}
	return nil
}

func (w *stripWorld) cpuMemNotWarn() error {
	for _, k := range []string{"cpu", "mem"} {
		l, err := w.widget(k)
		if err != nil {
			return err
		}
		if l.warn() {
			return fmt.Errorf("%s is in the warning state", k)
		}
	}
	return nil
}

func (w *stripWorld) focusRing() error {
	if err := w.everyWidgetIsLink(); err != nil {
		return err
	}
	if strings.Contains(w.page, `tabindex="-1"`) {
		return fmt.Errorf("a strip widget is removed from the tab order")
	}
	if !regexp.MustCompile(`\.rd :focus-visible \{[^}]*outline: 2px solid`).MatchString(w.css) {
		return fmt.Errorf("the stylesheet has no focus ring for .rd links")
	}
	return nil
}

// openStatusPage serves both Status features, which share these step texts:
// the running-table world opens the page when its Given steps set it up.
func (w *stripWorld) openStatusPage() error {
	if activeTitleLinks != nil && activeTitleLinks.recent != nil && activeTitleLinks.recent.store != nil {
		return activeTitleLinks.open(false)
	}
	if activeTaskSections != nil && activeTaskSections.store != nil {
		return activeTaskSections.openStatus()
	}
	if activeTasksTableElapsed != nil && activeTasksTableElapsed.store != nil {
		return activeTasksTableElapsed.get("/")
	}
	if activeAllRunning != nil && activeAllRunning.server != nil {
		return activeAllRunning.openStatus()
	}
	if activeRunningTable != nil && activeRunningTable.ready {
		return activeRunningTable.open()
	}
	return w.openStatus()
}

func (w *stripWorld) viewAtWidths() error { return w.openStatus() }

func (w *stripWorld) noOverflow() error {
	if !regexp.MustCompile(`\.rd \.strip \{[^}]*flex-wrap: wrap`).MatchString(w.css) {
		return fmt.Errorf("the strip does not wrap, so it can widen the page at 375px")
	}
	return nil
}
