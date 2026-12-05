package features_test

import "github.com/cucumber/godog"

// Step definitions for features/daemon_shutdown.feature (wrapped_cloche-aa6).
//
// L1 steps drive the shutdown command surface (refusal lists host and
// container runs; --force cancels host runs and prints their IDs).
// L2 steps drive a real daemon shutdown: host runs cancelled and awaited,
// no new step started, gRPC server stopped with a timeout, process exits
// within the bound, and SIGTERM taking the same path.
//
// Every step is a pending stub until its layer implements it.

func init() { registerScenarios(initDaemonShutdownScenarios) }

func initDaemonShutdownScenarios(ctx *godog.ScenarioContext) {
	// ---- L1: shutdown command surface ----

	ctx.Step(`^the daemon is running with active host runs "([^"]*)" and "([^"]*)"$`, func(a, b string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the daemon is running with active host runs "([^"]*)"$`, func(id string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the daemon has an active container run "([^"]*)"$`, func(id string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the daemon is running with no active runs$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the user runs "(cloche shutdown(?: --force)?)"$`, func(cmd string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the shutdown command succeeds$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the shutdown command is refused$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the shutdown output says it cancelled (\d+) runs, naming "([^"]*)" and "([^"]*)"$`, func(n int, a, b string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the shutdown output does not mention cancelled runs$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^host runs "([^"]*)" and "([^"]*)" are cancelled$`, func(a, b string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the refusal names the active run "([^"]*)"$`, func(id string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^host run "([^"]*)" is still running$`, func(id string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the user asks for help on "cloche shutdown"$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the help says --force cancels active host and container runs$`, func() error {
		return godog.ErrPending // pending: L1
	})

	// ---- L2: bounded daemon shutdown ----

	ctx.Step(`^the daemon process is running with active host runs "([^"]*)" and "([^"]*)" each in a long-running step$`, func(a, b string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the daemon process is running a host run "([^"]*)" whose current step is long-running and has a next step$`, func(id string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the daemon process is running a host run "([^"]*)" whose next step runs "cloche get temp_file_dir"$`, func(id string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the daemon process is running a host run "([^"]*)" whose step ignores cancellation$`, func(id string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^an orchestration loop is running in the daemon process$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the user runs "cloche shutdown --force" while the current step of "([^"]*)" is running$`, func(id string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the daemon process receives SIGTERM$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the daemon process has exited$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the daemon process exits within the shutdown bound$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the daemon process did not need SIGKILL$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the current step of "([^"]*)" is cancelled$`, func(id string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the next step of "([^"]*)" is never started$`, func(id string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^host run "([^"]*)" ends as cancelled or failed$`, func(id string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the daemon log has no "connection refused" errors from host steps$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the orchestration loop starts no new runs$`, func() error {
		return godog.ErrPending // pending: L2
	})
}
