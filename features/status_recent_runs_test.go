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

// firstPage is the page size the Status page asks the server for.
const srFirstPage = 25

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

func (w *statusRecentWorld) press(what string) error {
	w.req.Actions = append(w.req.Actions, srAction{Do: what})
	return w.drive()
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

func (w *statusRecentWorld) wantSummary(finished, failed int) error {
	want := fmt.Sprintf("%d finished since your last visit at 08:14 · %d failed", finished, failed)
	if w.state.Summary != want {
		return fmt.Errorf("header is %q, want %q", w.state.Summary, want)
	}
	return nil
}

func (w *statusRecentWorld) headerReads() error { return w.wantSummary(5, 2) }

// reloadLater makes a second view at 13:00 after one more run finished at 12:30.
func (w *statusRecentWorld) reloadLater() error {
	if err := w.seedAll([]srRun{mkRun("later-0", "Finished after the first view", "failed", "at develop > test", 1, w.at("12:30"))}); err != nil {
		return err
	}
	w.req.Actions = append(w.req.Actions, srAction{Do: "reload", NowMs: w.at("13:00").UnixMilli()})
	return w.drive()
}

func (w *statusRecentWorld) pressed(failed, all string) error {
	if w.state.FailedPressed != failed || w.state.AllPressed != all {
		return fmt.Errorf("aria-pressed: Failed only %s, All %s", w.state.FailedPressed, w.state.AllPressed)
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
