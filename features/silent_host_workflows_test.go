package features_test

// Step definitions for silent_host_workflows.feature (wrapped_cloche-xa0).
// L1 (below): the list-tasks poll is silent on success and persisted on
// failure. It drives the real host.Runner, host.Loop and a real sqlite store;
// only the main workflow the loop dispatches is faked (fakeSilentMain).
// L2: one-off cleanup of existing rows plus vacuum, run against a temp db
// seeded by fakeSeed.

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
)

func init() { registerScenarios(initSilentHostWorkflowsScenarios) }

// silentHistoryTables are the tables a host run writes to: runs, steps (and
// the token usage on them), logs, and the activity feed attention reads.
var silentHistoryTables = []string{
	"runs", "step_executions", "log_files", "attempt_logs", "activity_log",
	"step_inputs", "step_polls",
}

type silentWorld struct {
	dir        string
	db         *sql.DB
	store      *sqlite.Store
	before     map[string]int
	tasks      string // what list-tasks prints
	fail       bool
	runID      string // a run made by the "normal workflow" step
	sizeBefore int64
	lastResult sqlite.PurgeListTasksResult
	mu         sync.Mutex
	started    []string
}

func (w *silentWorld) teardown() {
	if w.store != nil {
		w.store.Close()
	}
	if w.dir != "" {
		os.RemoveAll(w.dir)
	}
	*w = silentWorld{}
}

func (w *silentWorld) counts() (map[string]int, error) {
	out := map[string]int{}
	for _, t := range silentHistoryTables {
		var n int
		if err := w.db.QueryRow("SELECT COUNT(*) FROM " + t).Scan(&n); err != nil {
			return nil, fmt.Errorf("counting %s: %w", t, err)
		}
		out[t] = n
	}
	return out, nil
}

func (w *silentWorld) scalar(q string, args ...any) (int, error) {
	var n int
	err := w.db.QueryRow(q, args...).Scan(&n)
	return n, err
}

func (w *silentWorld) newProject() error {
	dir, err := os.MkdirTemp("", "silent-hosts-")
	if err != nil {
		return err
	}
	w.dir = dir
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "cloche.db")+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return err
	}
	w.db = db
	if w.store, err = sqlite.NewStoreWithDB(db); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755); err != nil {
		return err
	}
	if err := w.writeWorkflows(); err != nil {
		return err
	}
	w.before, err = w.counts()
	return err
}

// writeWorkflows rewrites the project's host workflows to match the scenario.
func (w *silentWorld) writeWorkflows() error {
	out := filepath.Join(w.dir, "poll.out")
	if err := os.WriteFile(out, []byte(w.tasks), 0o644); err != nil {
		return err
	}
	script := fmt.Sprintf("cat %s", out)
	if w.fail {
		script = "echo poll-went-wrong; exit 1"
	}
	src := fmt.Sprintf(`workflow list-tasks {
  host {}
  step fetch { run = %q results = [success, fail] }
  fetch:success -> done
  fetch:fail -> abort
}

workflow release-task {
  host {}
  step release { run = "true" results = [success, fail] }
  release:success -> done
  release:fail -> abort
}

workflow claim-task {
  host {}
  contract {
    kv:  task_id
    out: task_title
    out: task_body_path
  }
  step claim { run = "true" results = [success, fail] }
  claim:success -> done
  claim:fail -> abort
}

workflow normal {
  host {}
  step build { run = "echo building" results = [success, fail] }
  build:success -> done
  build:fail -> abort
}
`, script)
	return os.WriteFile(filepath.Join(w.dir, ".cloche", "host.cloche"), []byte(src), 0o644)
}

// poll is what the daemon's orchestration loop does for list-tasks
// (grpc createPhaseLoop): a Runner holding only the store.
func (w *silentWorld) poll() ([]host.Task, error) {
	if err := w.writeWorkflows(); err != nil {
		return nil, err
	}
	runner := &host.Runner{Store: w.store}
	tasks, _, err := host.RunListTasksWorkflow(context.Background(), runner, w.dir)
	return tasks, err
}

func (w *silentWorld) polls(n int, fail bool) error {
	w.fail = fail
	for i := 0; i < n; i++ {
		if _, err := w.poll(); fail != (err != nil) {
			return fmt.Errorf("poll %d: failed=%v, want %v (err %v)", i, err != nil, fail, err)
		}
	}
	return nil
}

// fakeSilentMain stands in for the main workflow the loop dispatches. It
// records which tasks it was asked to run and writes no rows.
// TODO: none planned; dispatch is not the layer under test.
func (w *silentWorld) fakeSilentMain(_ context.Context, _, taskID, _, _ string) (*host.RunResult, error) {
	w.mu.Lock()
	w.started = append(w.started, taskID)
	w.mu.Unlock()
	return &host.RunResult{State: domain.RunStateSucceeded}, nil
}

// pollThroughLoop runs one loop iteration whose list-tasks is the real poll.
func (w *silentWorld) pollThroughLoop() error {
	if err := w.writeWorkflows(); err != nil {
		return err
	}
	loop := host.NewPhaseLoop(host.LoopConfig{ProjectDir: w.dir, Once: true}, w.store,
		func(ctx context.Context, projDir string) ([]host.Task, error) {
			tasks, _, err := host.RunListTasksWorkflow(ctx, &host.Runner{Store: w.store}, projDir)
			return tasks, err
		}, w.fakeSilentMain)
	done := make(chan struct{})
	loop.SetOnAttemptComplete(func(string) { close(done) })
	loop.Start()
	defer loop.Stop()
	select {
	case <-done:
		return nil
	case <-time.After(15 * time.Second):
		return fmt.Errorf("the loop did not finish an attempt")
	}
}

func (w *silentWorld) unchanged() error {
	now, err := w.counts()
	if err != nil {
		return err
	}
	for _, t := range silentHistoryTables {
		if now[t] != w.before[t] {
			return fmt.Errorf("table %s went from %d to %d rows", t, w.before[t], now[t])
		}
	}
	return nil
}

func initSilentHostWorkflowsScenarios(ctx *godog.ScenarioContext) {
	w := &silentWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.teardown()
		return c, nil
	})

	// L1
	ctx.Step(`^a project with an empty run history$`, w.newProject)
	ctx.Step(`^list-tasks reports the ready task "([^"]*)"$`, func(id string) error {
		w.tasks = fmt.Sprintf(`{"id":%q,"status":"open","title":"Ready work"}`+"\n", id)
		return nil
	})
	ctx.Step(`^the orchestration loop polls list-tasks and it succeeds$`, func() error {
		if len(w.tasks) > 0 { // a reported task goes through the loop
			w.fail = false
			return w.pollThroughLoop()
		}
		return w.polls(1, false)
	})
	ctx.Step(`^no runs, steps, logs, attention items or usage rows were added$`, w.unchanged)
	ctx.Step(`^the loop dispatches "([^"]*)"$`, func(id string) error {
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, s := range w.started {
			if s == id {
				return nil
			}
		}
		return fmt.Errorf("task %q was not dispatched (dispatched: %v)", id, w.started)
	})

	// L2: one-off cleanup of existing list-tasks history.
}

// fullLogHas checks the run's full.log, where log readers look for it.
func (w *silentWorld) fullLogHas(want string) error {
	run, err := w.store.GetRun(context.Background(), w.runID)
	if err != nil {
		return err
	}
	dir := filepath.Join(w.dir, ".cloche", run.ID, "output")
	if run.TaskID != "" && run.AttemptID != "" {
		dir = filepath.Join(w.dir, ".cloche", "logs", run.TaskID, run.AttemptID)
	}
	data, err := os.ReadFile(filepath.Join(dir, "full.log"))
	if err != nil {
		return err
	}
	if !contains(string(data), want) {
		return fmt.Errorf("full.log lacks %q: %s", want, data)
	}
	return nil
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

// fakeSeed fills the db with `lt` succeeded list-tasks runs and `other` runs
// of another workflow, each with a step (carrying usage), a log file, an
// input and an activity entry, so the cleanup has every child table to hit.
func (w *silentWorld) fakeSeed(lt, other int) error {
	if err := w.newProject(); err != nil {
		return err
	}
	ctx := context.Background()
	payload := strings.Repeat("x", 2000)
	seed := func(id, wf string) error {
		run := domain.NewRun(id, wf)
		run.ProjectDir = w.dir
		run.State = domain.RunStateSucceeded
		if err := w.store.CreateRun(ctx, run); err != nil {
			return err
		}
		now := time.Now()
		if err := w.store.SaveCapture(ctx, id, &domain.StepExecution{StepName: "fetch", Result: "success", StartedAt: now, CompletedAt: now,
			Usage: &domain.TokenUsage{InputTokens: 10, OutputTokens: 5}}); err != nil {
			return err
		}
		for _, q := range []string{
			fmt.Sprintf(`INSERT INTO log_files (run_id, step_name, file_type, file_path, file_size, created_at) VALUES ('%s','fetch','full','/x/%s.log',1,'2026-01-01T00:00:00Z')`, id, id),
			fmt.Sprintf(`INSERT INTO step_inputs (run_id, step_name, attempt, kind, content, created_at) VALUES ('%s','fetch',1,'script','%s','2026-01-01T00:00:00Z')`, id, payload),
			fmt.Sprintf(`INSERT INTO activity_log (ts, kind, project_dir, workflow, step) VALUES ('2026-01-01T00:00:00Z','step_completed','%s','%s','fetch')`, w.dir, wf),
		} {
			if _, err := w.db.Exec(q); err != nil {
				return err
			}
		}
		return nil
	}
	for i := 0; i < lt; i++ {
		if err := seed(fmt.Sprintf("lt-%d", i), "list-tasks"); err != nil {
			return err
		}
	}
	for i := 0; i < other; i++ {
		if err := seed(fmt.Sprintf("dev-%d", i), "develop"); err != nil {
			return err
		}
	}
	return nil
}

func (w *silentWorld) cleanup() error {
	var err error
	w.lastResult, err = w.store.PurgeListTasksRuns(context.Background(), 20)
	return err
}
