package features_test

// Step definitions for run_base_branch.feature (wrapped_cloche-p7m: cloche run
// --base). They drive the real cloche binary against the real gRPC server and
// sqlite store, on the base-branch harness. Containers are directories: see
// runBaseRuntime in run_base_seed_test.go.

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initRunBaseBranchScenarios) }

type runBaseWorld struct {
	baseBranchWorld
	runErr error  // from the last `cloche run`
	taskID string // the task that run created

	fake     *runBaseRuntime
	runID    string // the run the L2 steps started
	hostHead string // the project's HEAD before that run
}

// started checks the command succeeded and made a task whose run completes.
func (w *runBaseWorld) started() error {
	if w.runErr != nil {
		return w.runErr
	}
	if !strings.Contains(w.stdout, "Started run: ") {
		return fmt.Errorf("no run reported:\n%s", w.stdout)
	}
	tasks, err := w.store.ListTasks(context.Background(), "")
	if err != nil || len(tasks) != 1 {
		return fmt.Errorf("want one task, got %d: %v", len(tasks), err)
	}
	w.taskID = tasks[0].ID
	return w.waitForRuns(1)
}

// waitForRuns waits until n of the task's attempts have succeeded, so no run
// is still writing when the scenario is torn down.
func (w *runBaseWorld) waitForRuns(n int) error {
	deadline := time.Now().Add(20 * time.Second)
	for {
		attempts, err := w.store.ListAttempts(context.Background(), w.taskID)
		if err != nil {
			return err
		}
		succeeded := 0
		for _, a := range attempts {
			if a.Result == domain.AttemptResultSucceeded {
				succeeded++
			}
		}
		if succeeded >= n {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out: %d of %d attempts succeeded", succeeded, n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (w *runBaseWorld) failedMentioning(text string) error {
	if w.runErr == nil {
		return fmt.Errorf("cloche run succeeded:\n%s", w.stdout)
	}
	// The wrapped error starts with the command line, which repeats the
	// arguments; only the command's own output counts.
	_, output, _ := strings.Cut(w.runErr.Error(), "\n")
	if !strings.Contains(output, text) {
		return fmt.Errorf("error output does not mention %q: %v", text, w.runErr)
	}
	return nil
}

func (w *runBaseWorld) nothingCreated() error {
	db, err := sql.Open("sqlite", w.dbPath())
	if err != nil {
		return err
	}
	defer db.Close()
	for _, table := range []string{"tasks", "attempts", "runs"} {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			return fmt.Errorf("%d rows in %s, want none", n, table)
		}
	}
	return nil
}

func initRunBaseBranchScenarios(ctx *godog.ScenarioContext) {
	w := &runBaseWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = runBaseWorld{}
		w.fake = &runBaseRuntime{}
		w.runtime = w.fake
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.teardown()
		w.fake.restoreEnv()
		return c, nil
	})

	initRunBaseSeedingSteps(ctx, w)
}
