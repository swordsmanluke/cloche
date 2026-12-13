package features_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initStatusRecentRunsScenarios) }

// Step definitions for status_recent_runs.feature.
//
// The real web handler runs over an in-memory sqlite store seeded here (runs,
// tasks, attempts, step captures). The real Status template and
// static/status-recent.js are booted in jsdom by
// internal/adapters/web/status-recent-scenario-driver.js, which fetches
// /api/recent-runs from that server, so display, header counts, divider,
// last-visit, toggle, paging, empty and error states are exercised end to end.
// Layout at 375px is checked on the stylesheet here and measured in a browser
// by internal/adapters/web/web-status-recent-layout.test.js.
// The driver needs node (with fetch) and `npm install` in internal/adapters/web;
// without them the steps fail with an error that says what to install.
func initStatusRecentRunsScenarios(ctx *godog.ScenarioContext) {
	w := &statusRecentWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = statusRecentWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^the\ console\ is\ open\ on\ the\ Status\ page$`, w.openStatus)
	ctx.Step(`^this\ browser\ last\ visited\ at\ 08:14$`, w.lastVisitedAt0814)
	ctx.Step(`^runs\ have\ finished,\ including\ one\ that\ passed\ on\ its\ first\ attempt$`, w.runsIncludingFirstAttemptPass)
	ctx.Step(`^the\ user\ views\ the\ Recent\ panel$`, w.viewPanel)
	ctx.Step(`^each\ row\ shows\ Task,\ Workflow,\ Outcome,\ Attempts,\ Duration,\ Tokens\ and\ Finished$`, w.eachRowShowsColumns)
	ctx.Step(`^the\ Outcome\ cell\ has\ a\ pill\ with\ a\ note\ such\ as\ "on\ the\ retry"\ or\ "at\ develop\ >\ test"$`, w.outcomeHasPillAndNote)
	ctx.Step(`^the\ Recent\ panel\ scrolls\ sideways\ inside\ itself\ on\ a\ 375px\ screen\ without\ the\ page\ overflowing$`, w.panelScrollsInside)
	ctx.Step(`^5\ runs\ finished\ since\ 08:14\ and\ 2\ of\ them\ failed$`, func() error { return w.runsSince(5, 2, 0) })
	ctx.Step(`^the\ header\ reads\ "5\ finished\ since\ your\ last\ visit\ at\ 08:14\ ·\ 2\ failed"$`, w.headerReads)
	ctx.Step(`^5\ runs\ finished\ since\ 08:14\ and\ 4\ finished\ before\ it$`, func() error { return w.runsSince(5, 2, 4) })
	ctx.Step(`^a\ "Before\ your\ last\ visit"\ row\ sits\ after\ the\ 5\ newer\ runs\ and\ before\ the\ 4\ older\ ones$`, w.dividerBetween)
	ctx.Step(`^the\ older\ runs'\ titles\ are\ shown\ in\ the\ secondary\ text\ colour$`, w.olderTitlesSecondary)
	ctx.Step(`^every\ listed\ run\ finished\ after\ 08:14$`, func() error { return w.runsSince(5, 2, 0) })
	ctx.Step(`^the\ header\ counts\ all\ listed\ runs$`, w.headerCountsAll)
	ctx.Step(`^there\ is\ no\ "Before\ your\ last\ visit"\ row$`, w.noDivider)
	ctx.Step(`^5\ runs\ finished\ since\ 08:14$`, func() error { return w.runsSince(5, 2, 0) })
	ctx.Step(`^the\ user\ reloads\ the\ Status\ page\ later$`, w.reloadLater)
	ctx.Step(`^the\ header\ counts\ only\ runs\ that\ finished\ after\ the\ previous\ view$`, w.headerCountsAfterPreviousView)
	ctx.Step(`^the\ Recent\ panel\ lists\ passed\ and\ failed\ runs$`, func() error { return w.runsSince(5, 2, 4) })
	ctx.Step(`^the\ user\ presses\ "Failed\ only"$`, func() error { return w.press("failed") })
	ctx.Step(`^only\ failed\ runs\ are\ listed$`, w.onlyFailedListed)
	ctx.Step(`^"Failed\ only"\ reports\ aria\-pressed\ true\ and\ "All"\ reports\ aria\-pressed\ false$`, func() error { return w.pressed("true", "false") })
	ctx.Step(`^the\ user\ has\ pressed\ "Failed\ only"$`, w.hasPressedFailedOnly)
	ctx.Step(`^the\ user\ presses\ "All"$`, func() error { return w.press("all") })
	ctx.Step(`^passed\ and\ failed\ runs\ are\ listed\ again$`, w.allListedAgain)
	ctx.Step(`^"All"\ reports\ aria\-pressed\ true$`, func() error { return w.allPressedTrue() })
	ctx.Step(`^there\ are\ more\ finished\ runs\ than\ fit\ on\ the\ first\ page$`, w.moreThanOnePage)
	ctx.Step(`^the\ user\ presses\ "Load\ earlier"$`, func() error { return w.press("load") })
	ctx.Step(`^older\ runs\ are\ appended\ below\ the\ existing\ rows\ without\ duplicates$`, w.olderAppended)
	ctx.Step(`^once\ no\ older\ runs\ remain\ the\ "Load\ earlier"\ button\ is\ hidden$`, w.loadEarlierHidden)

	ctx.Step(`^there\ are\ more\ failed\ runs\ than\ fit\ on\ the\ first\ page$`, w.moreFailedThanOnePage)
	ctx.Step(`^the\ user\ presses\ "Failed\ only"\ and\ then\ "Load\ earlier"$`, w.pressFailedThenLoad)
	ctx.Step(`^the\ older\ failed\ runs\ are\ appended\ and\ no\ passed\ runs\ appear$`, w.olderFailedAppended)
	ctx.Step(`^no\ runs\ have\ finished\ yet$`, func() error { return nil })
	ctx.Step(`^the\ panel\ explains\ there\ are\ no\ finished\ runs$`, w.explainsNoRuns)
	ctx.Step(`^it\ offers\ a\ next\ action\ to\ start\ a\ run$`, w.offersStartRun)
	ctx.Step(`^the\ recent\ runs\ cannot\ be\ loaded$`, w.serverDown)
	ctx.Step(`^the\ panel\ shows\ an\ error\ message$`, w.showsError)
	ctx.Step(`^it\ offers\ a\ "Try\ again"\ action$`, w.offersTryAgain)
}

type srRun struct {
	RunID      string `json:"-"` // the stored run's ID when set; default is ID + "-run"
	ID         string `json:"id"`
	Title      string `json:"title"`
	Project    string `json:"project"`
	Workflow   string `json:"workflow"`
	Outcome    string `json:"outcome"`
	Note       string `json:"note"`
	Attempts   int    `json:"attempts"`
	DurationS  int    `json:"durationSec"`
	Tokens     int    `json:"tokens"`
	FinishedAt string `json:"finishedAt"`
}

type srAction struct {
	Do    string `json:"do"`
	NowMs int64  `json:"nowMs,omitempty"`
}

type srRequest struct {
	BaseURL     string     `json:"baseUrl"`
	Project     string     `json:"project,omitempty"`
	NowMs       int64      `json:"nowMs"`
	LastVisitMs *int64     `json:"lastVisitMs"`
	Actions     []srAction `json:"actions"`
}

type srRow struct {
	Divider  string   `json:"divider"`
	ID       string   `json:"id"`
	Outcome  string   `json:"outcome"`
	Earlier  bool     `json:"earlier"`
	Cells    []string `json:"cells"`
	Href     string   `json:"href"`
	LogsHref string   `json:"logsHref"`
	Pill     string   `json:"pill"`
	Note     string   `json:"note"`
}

type srState struct {
	Summary       string   `json:"summary"`
	Rows          []srRow  `json:"rows"`
	Headers       []string `json:"headers"`
	AllPressed    string   `json:"allPressed"`
	FailedPressed string   `json:"failedPressed"`
	LoadHidden    bool     `json:"loadHidden"`
	Stored        string   `json:"stored"`
	EmptyShown    bool     `json:"emptyShown"`
	EmptyText     string   `json:"emptyText"`
	StartLink     string   `json:"startLink"`
	ErrorShown    bool     `json:"errorShown"`
	RetryLabel    string   `json:"retryLabel"`
}

type statusRecentWorld struct {
	store  *sqlite.Store
	server *httptest.Server
	page   string
	css    string

	day      time.Time // the scenario's day, UTC
	req      srRequest
	runs     []srRun // what was seeded into the store, newest first
	state    *srState
	newCount int
	oldCount int
}

func (w *statusRecentWorld) close() {
	if w.server != nil {
		w.server.Close()
	}
	if w.store != nil {
		w.store.Close()
	}
}

func (w *statusRecentWorld) openStatus() error {
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store = store
	h, err := web.NewHandler(store, store, web.WithTaskStore(store))
	if err != nil {
		return err
	}
	w.server = httptest.NewServer(h)
	base := &webRedesignWorld{server: w.server}
	if w.page, err = base.get("/"); err != nil {
		return err
	}
	if w.css, err = base.get("/static/style.css"); err != nil {
		return err
	}
	w.day = time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	w.req.BaseURL = w.server.URL
	return nil
}

func (w *statusRecentWorld) at(hhmm string) time.Time {
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		panic(err)
	}
	return w.day.Add(time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute)
}

func (w *statusRecentWorld) lastVisitedAt0814() error {
	ms := w.at("08:14").UnixMilli()
	w.req.LastVisitMs = &ms
	w.req.NowMs = w.at("12:00").UnixMilli()
	return nil
}

func mkRun(id, title, outcome, note string, attempts int, finished time.Time) srRun {
	return srRun{ID: id, Title: title, Project: "cloche", Workflow: "develop", Outcome: outcome, Note: note,
		Attempts: attempts, DurationS: 600, Tokens: 12000, FinishedAt: finished.UTC().Format(time.RFC3339)}
}

// seed stores r as a finished run of its own task: Attempts attempts, the last
// one being this run, which for a failed run stopped at its "test" step.
func (w *statusRecentWorld) seed(r srRun) error {
	ctx := context.Background()
	dir := "/work/" + r.Project
	finished, err := time.Parse(time.RFC3339, r.FinishedAt)
	if err != nil {
		return err
	}
	task := &domain.Task{ID: r.ID, Title: r.Title, Source: domain.TaskSourceExternal, ProjectDir: dir, CreatedAt: finished.Add(-24 * time.Hour)}
	if err := w.store.SaveTask(ctx, task); err != nil {
		return err
	}
	result := map[string]domain.AttemptResult{"passed": domain.AttemptResultSucceeded, "failed": domain.AttemptResultFailed}[r.Outcome]
	var attemptID string
	for i := 1; i <= r.Attempts; i++ {
		attemptID = fmt.Sprintf("%s-att%d", r.ID, i)
		res := domain.AttemptResultFailed
		if i == r.Attempts {
			res = result
		}
		a := &domain.Attempt{ID: attemptID, TaskID: r.ID, StartedAt: finished.Add(-time.Duration(r.Attempts-i+1) * time.Hour), Result: res}
		if err := w.store.SaveAttempt(ctx, a); err != nil {
			return err
		}
	}
	runID := r.RunID
	if runID == "" {
		runID = r.ID + "-run"
	}
	run := domain.NewRun(runID, r.Workflow)
	run.ProjectDir, run.TaskID, run.TaskTitle, run.AttemptID = dir, r.ID, r.Title, attemptID
	run.State = map[string]domain.RunState{"passed": domain.RunStateSucceeded, "failed": domain.RunStateFailed}[r.Outcome]
	run.CompletedAt = finished
	run.StartedAt = finished.Add(-time.Duration(r.DurationS) * time.Second)
	if err := w.store.CreateRun(ctx, run); err != nil {
		return err
	}
	if r.Outcome == "failed" {
		return w.store.SaveCapture(ctx, run.ID, &domain.StepExecution{StepName: "test", Result: "fail", StartedAt: run.StartedAt, CompletedAt: finished})
	}
	return nil
}

func (w *statusRecentWorld) seedAll(runs []srRun) error {
	w.runs = append(w.runs, runs...)
	for _, r := range runs {
		if err := w.seed(r); err != nil {
			return err
		}
	}
	return nil
}

// runsSince lists newest first: fresh runs after 08:14 (failed of them failing),
// then earlier runs before it.
func (w *statusRecentWorld) runsSince(fresh, failed, earlier int) error {
	var runs []srRun
	for i := 0; i < fresh; i++ {
		outcome, note := "passed", ""
		if i < failed {
			outcome, note = "failed", "at develop > test"
		}
		runs = append(runs, mkRun(fmt.Sprintf("new-%d", i), fmt.Sprintf("New task %d", i), outcome, note, 1,
			w.at("11:00").Add(-time.Duration(i)*30*time.Minute)))
	}
	for i := 0; i < earlier; i++ {
		outcome, note := "passed", ""
		if i == 0 {
			outcome, note = "failed", "at develop > test"
		}
		runs = append(runs, mkRun(fmt.Sprintf("old-%d", i), fmt.Sprintf("Old task %d", i), outcome, note, 1,
			w.at("08:00").Add(-time.Duration(i)*30*time.Minute)))
	}
	w.newCount, w.oldCount = fresh, earlier
	return w.seedAll(runs)
}

func (w *statusRecentWorld) runsIncludingFirstAttemptPass() error {
	return w.seedAll([]srRun{
		mkRun("a-1", "Passed first time", "passed", "", 1, w.at("11:00")),
		mkRun("a-2", "Passed on retry", "passed", "on the retry", 2, w.at("10:00")),
		mkRun("a-3", "Failed at test", "failed", "at develop > test", 3, w.at("09:00")),
	})
}

// firstPage is the page size the Status page asks the server for.
const srFirstPage = 25

func (w *statusRecentWorld) moreThanOnePage() error {
	var runs []srRun
	for i := 0; i < srFirstPage+2; i++ {
		runs = append(runs, mkRun(fmt.Sprintf("run-%02d", i), fmt.Sprintf("Task %d", i), "passed", "", 1,
			w.at("11:00").Add(-time.Duration(i)*10*time.Minute)))
	}
	return w.seedAll(runs)
}

// moreFailedThanOnePage interleaves passed runs among srFirstPage+3 failed ones.
func (w *statusRecentWorld) moreFailedThanOnePage() error {
	var runs []srRun
	for i := 0; i < srFirstPage+3; i++ {
		runs = append(runs,
			mkRun(fmt.Sprintf("fail-%02d", i), fmt.Sprintf("Failing task %d", i), "failed", "at develop > test", 1,
				w.at("11:00").Add(-time.Duration(i)*20*time.Minute)),
			mkRun(fmt.Sprintf("pass-%02d", i), fmt.Sprintf("Passing task %d", i), "passed", "", 1,
				w.at("11:00").Add(-time.Duration(i)*20*time.Minute-10*time.Minute)))
	}
	return w.seedAll(runs)
}

// drive runs the real page script over the scenario's runs and actions.
func (w *statusRecentWorld) drive() error {
	if w.page == "" {
		return fmt.Errorf("the Status page was not opened")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return fmt.Errorf("node is not installed: install Node.js 18+ to run the Status page driver: %w", err)
	}
	dir, err := filepath.Abs("../internal/adapters/web")
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "node_modules", "jsdom")); err != nil {
		return fmt.Errorf("jsdom is missing: run `npm install` in internal/adapters/web: %w", err)
	}
	in, _ := json.Marshal(w.req)
	if w.req.BaseURL == "" {
		return fmt.Errorf("the console was not opened")
	}
	cmd := exec.Command(node, "status-recent-scenario-driver.js")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TZ=UTC")
	cmd.Stdin = bytes.NewReader(in)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("status page driver: %v: %s", err, stderr.String())
	}
	w.state = &srState{}
	return json.Unmarshal(out.Bytes(), w.state)
}

func (w *statusRecentWorld) viewPanel() error { return w.drive() }

func (w *statusRecentWorld) press(what string) error {
	w.req.Actions = append(w.req.Actions, srAction{Do: what})
	return w.drive()
}

func (w *statusRecentWorld) hasPressedFailedOnly() error {
	if err := w.runsSince(5, 2, 4); err != nil {
		return err
	}
	return w.press("failed")
}

func (w *statusRecentWorld) runRows() []srRow {
	var rows []srRow
	for _, r := range w.state.Rows {
		if r.Divider == "" {
			rows = append(rows, r)
		}
	}
	return rows
}

func (w *statusRecentWorld) eachRowShowsColumns() error {
	want := []string{"Task", "Workflow", "Outcome", "Attempts", "Duration", "Tokens", "Finished"}
	if !slices.Equal(w.state.Headers, want) {
		return fmt.Errorf("columns are %v, want %v", w.state.Headers, want)
	}
	rows := w.runRows()
	if len(rows) != len(w.runs) {
		return fmt.Errorf("%d rows for %d runs", len(rows), len(w.runs))
	}
	for _, r := range rows {
		if len(r.Cells) != len(want) {
			return fmt.Errorf("row %s has %d cells, want %d", r.ID, len(r.Cells), len(want))
		}
	}
	return nil
}

func (w *statusRecentWorld) outcomeHasPillAndNote() error {
	notes := map[string]string{}
	for _, r := range w.runRows() {
		if r.Pill == "" {
			return fmt.Errorf("row %s has no outcome pill", r.ID)
		}
		notes[r.ID] = r.Note
	}
	if notes["a-2"] != "on the retry" || notes["a-3"] != "at develop > test" {
		return fmt.Errorf("outcome notes are %v", notes)
	}
	return nil
}

func (w *statusRecentWorld) panelScrollsInside() error {
	if !strings.Contains(w.page, `content="width=device-width, initial-scale=1"`) {
		return fmt.Errorf("no device-width viewport")
	}
	base := &webRedesignWorld{css: w.css}
	if err := base.wantDeclared(".rd .panel", "overflow-x", "auto"); err != nil {
		return err
	}
	if err := base.wantDeclared(".rd .rd-recent-table", "min-width", "var(--recent-min)"); err != nil {
		return err
	}
	if !regexp.MustCompile(`class="panel"[^>]*>\s*<div class="rd-recent-table"`).MatchString(w.page) {
		return fmt.Errorf("the table is not inside a panel")
	}
	return nil
}

func (w *statusRecentWorld) wantSummary(finished, failed int) error {
	want := fmt.Sprintf("%d finished since your last visit at 08:14 · %d failed", finished, failed)
	if w.state.Summary != want {
		return fmt.Errorf("header is %q, want %q", w.state.Summary, want)
	}
	return nil
}

func (w *statusRecentWorld) headerReads() error { return w.wantSummary(5, 2) }

func (w *statusRecentWorld) dividerBetween() error {
	var idx []int
	for i, r := range w.state.Rows {
		if r.Divider != "" {
			idx = append(idx, i)
		}
	}
	if len(idx) != 1 || w.state.Rows[idx[0]].Divider != "Before your last visit" {
		return fmt.Errorf("want one \"Before your last visit\" row, got rows %+v", w.state.Rows)
	}
	if idx[0] != w.newCount || len(w.state.Rows)-1-idx[0] != w.oldCount {
		return fmt.Errorf("divider at %d of %d rows, want after %d and before %d", idx[0], len(w.state.Rows), w.newCount, w.oldCount)
	}
	return nil
}

func (w *statusRecentWorld) olderTitlesSecondary() error {
	for _, r := range w.runRows() {
		if r.Earlier != strings.HasPrefix(r.ID, "old-") {
			return fmt.Errorf("row %s earlier=%v", r.ID, r.Earlier)
		}
	}
	base := &webRedesignWorld{css: w.css}
	return base.wantDeclared(".rd .rd-recent-earlier .rd-recent-title", "color", "var(--tx2)")
}

func (w *statusRecentWorld) headerCountsAll() error {
	return w.wantSummary(len(w.runs), 2)
}

func (w *statusRecentWorld) noDivider() error {
	if len(w.state.Rows) != len(w.runRows()) {
		return fmt.Errorf("a divider row is shown")
	}
	return nil
}

// reloadLater makes a second view at 13:00 after one more run finished at 12:30.
func (w *statusRecentWorld) reloadLater() error {
	if err := w.seedAll([]srRun{mkRun("later-0", "Finished after the first view", "failed", "at develop > test", 1, w.at("12:30"))}); err != nil {
		return err
	}
	w.req.Actions = append(w.req.Actions, srAction{Do: "reload", NowMs: w.at("13:00").UnixMilli()})
	return w.drive()
}

func (w *statusRecentWorld) headerCountsAfterPreviousView() error {
	// The first view was at 12:00, so only the 12:30 run is new.
	if w.state.Summary != "1 finished since your last visit at 12:00 · 1 failed" {
		return fmt.Errorf("header is %q", w.state.Summary)
	}
	if w.state.Stored != fmt.Sprint(w.at("13:00").UnixMilli()) {
		return fmt.Errorf("stored last visit is %s, want the second view's time", w.state.Stored)
	}
	return nil
}

func (w *statusRecentWorld) onlyFailedListed() error {
	rows := w.runRows()
	if len(rows) == 0 {
		return fmt.Errorf("no rows listed")
	}
	for _, r := range rows {
		if r.Outcome != "failed" {
			return fmt.Errorf("row %s is %s", r.ID, r.Outcome)
		}
	}
	return nil
}

func (w *statusRecentWorld) pressed(failed, all string) error {
	if w.state.FailedPressed != failed || w.state.AllPressed != all {
		return fmt.Errorf("aria-pressed: Failed only %s, All %s", w.state.FailedPressed, w.state.AllPressed)
	}
	return nil
}

func (w *statusRecentWorld) allListedAgain() error {
	if len(w.runRows()) != len(w.runs) {
		return fmt.Errorf("%d rows listed, want %d", len(w.runRows()), len(w.runs))
	}
	outcomes := map[string]bool{}
	for _, r := range w.runRows() {
		outcomes[r.Outcome] = true
	}
	if !outcomes["passed"] || !outcomes["failed"] {
		return fmt.Errorf("outcomes listed: %v", outcomes)
	}
	return nil
}

func (w *statusRecentWorld) allPressedTrue() error {
	if w.state.AllPressed != "true" || w.state.FailedPressed != "false" {
		return fmt.Errorf("aria-pressed: All %s, Failed only %s", w.state.AllPressed, w.state.FailedPressed)
	}
	return nil
}

func (w *statusRecentWorld) rowIDs() ([]string, error) {
	seen := map[string]bool{}
	var ids []string
	for _, r := range w.runRows() {
		if seen[r.ID] {
			return nil, fmt.Errorf("row %s is listed twice", r.ID)
		}
		seen[r.ID] = true
		ids = append(ids, r.ID)
	}
	return ids, nil
}

func (w *statusRecentWorld) olderAppended() error {
	ids, err := w.rowIDs()
	if err != nil {
		return err
	}
	var want []string
	for _, r := range w.runs {
		want = append(want, r.ID) // seeded newest first, so this is the page order
	}
	if !slices.Equal(ids, want) {
		return fmt.Errorf("rows are %v, want %v", ids, want)
	}
	if len(ids) <= srFirstPage {
		return fmt.Errorf("only %d rows: no older page was appended", len(ids))
	}
	return nil
}

func (w *statusRecentWorld) loadEarlierHidden() error {
	if !w.state.LoadHidden {
		return fmt.Errorf("Load earlier is still shown after the last page")
	}
	return nil
}

func (w *statusRecentWorld) pressFailedThenLoad() error {
	w.req.Actions = append(w.req.Actions, srAction{Do: "failed"}, srAction{Do: "load"})
	return w.drive()
}

func (w *statusRecentWorld) olderFailedAppended() error {
	ids, err := w.rowIDs()
	if err != nil {
		return err
	}
	var want []string
	for _, r := range w.runs {
		if r.Outcome == "failed" {
			want = append(want, r.ID)
		}
	}
	if !slices.Equal(ids, want) {
		return fmt.Errorf("rows are %v, want the %d failed runs %v", ids, len(want), want)
	}
	if len(ids) <= srFirstPage {
		return fmt.Errorf("only %d failed rows: no older failed page was appended", len(ids))
	}
	return w.loadEarlierHidden()
}

func (w *statusRecentWorld) explainsNoRuns() error {
	if !w.state.EmptyShown || !strings.Contains(w.state.EmptyText, "No runs have finished yet") {
		return fmt.Errorf("empty state shown=%v text=%q", w.state.EmptyShown, w.state.EmptyText)
	}
	if len(w.state.Rows) != 0 || w.state.ErrorShown {
		return fmt.Errorf("rows %d, error shown %v", len(w.state.Rows), w.state.ErrorShown)
	}
	return nil
}

func (w *statusRecentWorld) offersStartRun() error {
	if !strings.Contains(w.state.StartLink, "start a run") {
		return fmt.Errorf("no start-a-run action, got %q", w.state.StartLink)
	}
	return nil
}

// serverDown stops the server so every request from the page fails.
func (w *statusRecentWorld) serverDown() error {
	w.server.Close()
	return nil
}

func (w *statusRecentWorld) showsError() error {
	if !w.state.ErrorShown || w.state.EmptyShown || len(w.state.Rows) != 0 {
		return fmt.Errorf("error shown=%v, empty shown=%v, rows=%d", w.state.ErrorShown, w.state.EmptyShown, len(w.state.Rows))
	}
	return nil
}

func (w *statusRecentWorld) offersTryAgain() error {
	if !w.state.ErrorShown || w.state.RetryLabel != "Try again" {
		return fmt.Errorf("retry action is %q (error shown %v)", w.state.RetryLabel, w.state.ErrorShown)
	}
	return nil
}
