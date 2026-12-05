package features_test

// Step definitions for startup_release_orphaned_tasks.feature
// (wrapped_cloche-r3q: daemon restart must release task claims of orphaned
// auto runs). All steps are pending until their layer implements them:
//   L1 — startup sweep learns which runs it failed and reports/releases
//        their tasks through a releaser interface (fake in tests).
//   L2 — the releaser runs the project's real release-task phase.

import "github.com/cucumber/godog"

func init() { registerScenarios(initStartupReleaseOrphanedTasksScenarios) }

func initStartupReleaseOrphanedTasksScenarios(ctx *godog.ScenarioContext) {
	// ─── Given ───
	ctx.Step(`^project "([^"]*)" has a (running|waiting|pending) (auto|manual) run "([^"]*)" claiming task "([^"]*)"$`, orphanProjectHasActiveRunWithTask)
	ctx.Step(`^project "([^"]*)" has a running auto run "([^"]*)" with no task id$`, orphanProjectHasAutoRunWithoutTask)
	ctx.Step(`^project "([^"]*)" has a parked auto run "([^"]*)" claiming task "([^"]*)"$`, orphanProjectHasParkedRun)
	ctx.Step(`^task "([^"]*)" is in_progress in the task tracker$`, orphanTaskIsInProgress)
	ctx.Step(`^the "release-task" phase of project "([^"]*)" fails$`, orphanReleasePhaseFails)
	ctx.Step(`^the orchestration loop for project "([^"]*)" is enabled$`, orphanLoopEnabled)

	// ─── When ───
	ctx.Step(`^cloched starts up after an unclean shutdown$`, orphanClochedStartsUp)
	ctx.Step(`^the orchestration loop runs its next pass$`, orphanLoopRunsNextPass)

	// ─── Then ───
	ctx.Step(`^run "([^"]*)" is failed with reason "([^"]*)"$`, orphanRunIsFailedWithReason)
	ctx.Step(`^run "([^"]*)" is still parked$`, orphanRunIsStillParked)
	ctx.Step(`^the startup log contains "([^"]*)"$`, orphanStartupLogContains)
	ctx.Step(`^the startup log contains a warning mentioning task "([^"]*)"$`, orphanStartupLogWarnsAboutTask)
	ctx.Step(`^task "([^"]*)" is released exactly once$`, orphanTaskReleasedOnce)
	ctx.Step(`^task "([^"]*)" is not released$`, orphanTaskNotReleased)
	ctx.Step(`^no task release is attempted$`, orphanNoReleaseAttempted)
	ctx.Step(`^the "release-task" phase of project "([^"]*)" runs once for task "([^"]*)"$`, orphanReleasePhaseRanOnce)
	ctx.Step(`^task "([^"]*)" is open in the task tracker$`, orphanTaskIsOpen)
	ctx.Step(`^cloched finishes starting up$`, orphanClochedFinishesStartup)
	ctx.Step(`^a new run is dispatched for task "([^"]*)"$`, orphanNewRunDispatched)
}

func orphanProjectHasActiveRunWithTask(project, state, origin, runID, taskID string) error {
	return godog.ErrPending // pending: L1
}

func orphanProjectHasAutoRunWithoutTask(project, runID string) error {
	return godog.ErrPending // pending: L1
}

func orphanProjectHasParkedRun(project, runID, taskID string) error {
	return godog.ErrPending // pending: L1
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

func orphanClochedStartsUp() error {
	return godog.ErrPending // pending: L1
}

func orphanLoopRunsNextPass() error {
	return godog.ErrPending // pending: L2
}

func orphanRunIsFailedWithReason(runID, reason string) error {
	return godog.ErrPending // pending: L1
}

func orphanRunIsStillParked(runID string) error {
	return godog.ErrPending // pending: L1
}

func orphanStartupLogContains(text string) error {
	return godog.ErrPending // pending: L1
}

func orphanStartupLogWarnsAboutTask(taskID string) error {
	return godog.ErrPending // pending: L2
}

func orphanTaskReleasedOnce(taskID string) error {
	return godog.ErrPending // pending: L1
}

func orphanTaskNotReleased(taskID string) error {
	return godog.ErrPending // pending: L1
}

func orphanNoReleaseAttempted() error {
	return godog.ErrPending // pending: L1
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
