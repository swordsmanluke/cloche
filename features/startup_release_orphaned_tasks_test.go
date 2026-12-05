package features_test

// Step definitions for startup_release_orphaned_tasks.feature
// (wrapped_cloche-r3q: daemon restart must release task claims of orphaned
// auto runs). All steps are pending until their layer implements them:
//   L1 — startup sweep learns which runs it failed and reports/releases
//        their tasks through a releaser interface (fake in tests).
//   L2 — the releaser runs the project's real release-task phase.

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
)

func init() { registerScenarios(initStartupReleaseOrphanedTasksScenarios) }

// orphanFakeReleaser stands in for host.StaleTaskReleaser and records every
// release call as "projectDir|taskID".
type orphanFakeReleaser struct{ calls []string }

func (f *orphanFakeReleaser) ReleaseTask(_ context.Context, projectDir, taskID string) error {
	f.calls = append(f.calls, projectDir+"|"+taskID)
	return nil
}

func (f *orphanFakeReleaser) countTask(taskID string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasSuffix(c, "|"+taskID) {
			n++
		}
	}
	return n
}

type orphanCtx struct {
	store    *sqlite.Store
	releaser *orphanFakeReleaser
	log      bytes.Buffer
}

func (c *orphanCtx) ensureStore() error {
	if c.store != nil {
		return nil
	}
	st, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	c.store = st
	return nil
}

func (c *orphanCtx) addRun(project, state, origin, runID, taskID string) error {
	if err := c.ensureStore(); err != nil {
		return err
	}
	r := domain.NewRun(runID, "main")
	r.State = domain.RunState(state)
	r.ProjectDir = project
	r.TaskID = taskID
	r.IsHost = true
	r.UserInitiated = origin == "manual"
	return c.store.CreateRun(context.Background(), r)
}

func initStartupReleaseOrphanedTasksScenarios(ctx *godog.ScenarioContext) {
	c := &orphanCtx{}
	ctx.Before(func(cx context.Context, _ *godog.Scenario) (context.Context, error) {
		*c = orphanCtx{releaser: &orphanFakeReleaser{}}
		return cx, nil
	})
	ctx.After(func(cx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if c.store != nil {
			c.store.Close()
		}
		return cx, err
	})

	// ─── Given ───
	ctx.Step(`^project "([^"]*)" has a (running|waiting|pending) (auto|manual) run "([^"]*)" claiming task "([^"]*)"$`, c.orphanProjectHasActiveRunWithTask)
	ctx.Step(`^project "([^"]*)" has a running auto run "([^"]*)" with no task id$`, c.orphanProjectHasAutoRunWithoutTask)
	ctx.Step(`^project "([^"]*)" has a parked auto run "([^"]*)" claiming task "([^"]*)"$`, c.orphanProjectHasParkedRun)
	ctx.Step(`^task "([^"]*)" is in_progress in the task tracker$`, orphanTaskIsInProgress)
	ctx.Step(`^the "release-task" phase of project "([^"]*)" fails$`, orphanReleasePhaseFails)
	ctx.Step(`^the orchestration loop for project "([^"]*)" is enabled$`, orphanLoopEnabled)

	// ─── When ───
	ctx.Step(`^cloched starts up after an unclean shutdown$`, c.orphanClochedStartsUp)
	ctx.Step(`^the orchestration loop runs its next pass$`, orphanLoopRunsNextPass)

	// ─── Then ───
	ctx.Step(`^run "([^"]*)" is failed with reason "([^"]*)"$`, c.orphanRunIsFailedWithReason)
	ctx.Step(`^run "([^"]*)" is still parked$`, c.orphanRunIsStillParked)
	ctx.Step(`^the startup log contains "([^"]*)"$`, c.orphanStartupLogContains)
	ctx.Step(`^the startup log contains a warning mentioning task "([^"]*)"$`, orphanStartupLogWarnsAboutTask)
	ctx.Step(`^task "([^"]*)" is released exactly once$`, c.orphanTaskReleasedOnce)
	ctx.Step(`^task "([^"]*)" is not released$`, c.orphanTaskNotReleased)
	ctx.Step(`^no task release is attempted$`, c.orphanNoReleaseAttempted)
	ctx.Step(`^the "release-task" phase of project "([^"]*)" runs once for task "([^"]*)"$`, orphanReleasePhaseRanOnce)
	ctx.Step(`^task "([^"]*)" is open in the task tracker$`, orphanTaskIsOpen)
	ctx.Step(`^cloched finishes starting up$`, orphanClochedFinishesStartup)
	ctx.Step(`^a new run is dispatched for task "([^"]*)"$`, orphanNewRunDispatched)
}

func (c *orphanCtx) orphanProjectHasActiveRunWithTask(project, state, origin, runID, taskID string) error {
	return c.addRun(project, state, origin, runID, taskID)
}

func (c *orphanCtx) orphanProjectHasAutoRunWithoutTask(project, runID string) error {
	return c.addRun(project, "running", "auto", runID, "")
}

func (c *orphanCtx) orphanProjectHasParkedRun(project, runID, taskID string) error {
	return c.addRun(project, "parked", "auto", runID, taskID)
}

// orphanClochedStartsUp runs cloched's stale-run sweep the way
// cmd/cloched/main.go does, with the fake releaser in place of the real one.
func (c *orphanCtx) orphanClochedStartsUp() error {
	if err := c.ensureStore(); err != nil {
		return err
	}
	ctx := context.Background()
	failed, err := c.store.FailStaleRuns(ctx)
	if err != nil {
		return err
	}
	host.ReleaseOrphanedTasks(ctx, failed, c.releaser, &c.log)
	return nil
}

func (c *orphanCtx) orphanRunIsFailedWithReason(runID, reason string) error {
	r, err := c.store.GetRun(context.Background(), runID)
	if err != nil {
		return err
	}
	if r.State != domain.RunStateFailed || r.ErrorMessage != reason {
		return fmt.Errorf("run %s: state %q reason %q, want failed %q", runID, r.State, r.ErrorMessage, reason)
	}
	return nil
}

func (c *orphanCtx) orphanRunIsStillParked(runID string) error {
	r, err := c.store.GetRun(context.Background(), runID)
	if err != nil {
		return err
	}
	if r.State != domain.RunStateParked {
		return fmt.Errorf("run %s: state %q, want parked", runID, r.State)
	}
	return nil
}

func (c *orphanCtx) orphanStartupLogContains(text string) error {
	if !strings.Contains(c.log.String(), text) {
		return fmt.Errorf("startup log does not contain %q; log:\n%s", text, c.log.String())
	}
	return nil
}

func (c *orphanCtx) orphanTaskReleasedOnce(taskID string) error {
	if n := c.releaser.countTask(taskID); n != 1 {
		return fmt.Errorf("task %s released %d times, want 1 (calls: %v)", taskID, n, c.releaser.calls)
	}
	return nil
}

func (c *orphanCtx) orphanTaskNotReleased(taskID string) error {
	if n := c.releaser.countTask(taskID); n != 0 {
		return fmt.Errorf("task %s released %d times, want 0", taskID, n)
	}
	return nil
}

func (c *orphanCtx) orphanNoReleaseAttempted() error {
	if len(c.releaser.calls) != 0 {
		return fmt.Errorf("release calls: %v, want none", c.releaser.calls)
	}
	return nil
}

func orphanTaskIsInProgress(taskID string) error {
	return godog.ErrPending // pending: L2
}

func orphanReleasePhaseFails(project string) error {
	return godog.ErrPending // pending: L2
}

func orphanLoopEnabled(project string) error {
	return godog.ErrPending // pending: L2
}

func orphanLoopRunsNextPass() error {
	return godog.ErrPending // pending: L2
}

func orphanStartupLogWarnsAboutTask(taskID string) error {
	return godog.ErrPending // pending: L2
}

func orphanReleasePhaseRanOnce(project, taskID string) error {
	return godog.ErrPending // pending: L2
}

func orphanTaskIsOpen(taskID string) error {
	return godog.ErrPending // pending: L2
}

func orphanClochedFinishesStartup() error {
	return godog.ErrPending // pending: L2
}

func orphanNewRunDispatched(taskID string) error {
	return godog.ErrPending // pending: L2
}
