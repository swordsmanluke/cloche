package features_test

import "github.com/cucumber/godog"

func init() { registerScenarios(initDRAWakeStopScenarios) }

// Step definitions for dra_wake_stop.feature (wrapped_cloche-gx5).
//
// L1: cloche stop ends a DRA wake: no fallback launch, slot freed, session
//
//	record updated.
//
// L2: the stopped wake's slot is freed after the old container's teardown
//
//	(including the notes.md copy-back) or a bounded, injectable timeout; a
//	late teardown from the old run must not touch the newer wake.
func initDRAWakeStopScenarios(ctx *godog.ScenarioContext) {
	// Background / setup
	ctx.Step(`^the daemon is running with a DRA "([^"]*)"$`, draWakeStopPendingL1Args1)
	ctx.Step(`^a wake-up of "([^"]*)" is running with a stored session "([^"]*)"$`, draWakeStopPendingL1Args2)
	ctx.Step(`^a first wake-up of "([^"]*)" is running with no stored session$`, draWakeStopPendingL1Args1)

	// Actions
	ctx.Step(`^the user runs "cloche stop" on that wake run$`, draWakeStopPendingL1Args0)
	ctx.Step(`^the user runs "cloche dra wake ([^"]*)"$`, draWakeStopPendingL1Args1)
	ctx.Step(`^the DRA heartbeat fires$`, draWakeStopPendingL1Args0)
	ctx.Step(`^the resumed session fails without being stopped$`, draWakeStopPendingL1Args0)
	ctx.Step(`^the wake run ends as "([^"]*)"$`, draWakeStopPendingL1Args1)

	// Outcomes
	ctx.Step(`^a new wake-up of "([^"]*)" starts$`, draWakeStopPendingL1Args1)
	ctx.Step(`^a new wake-up of "([^"]*)" can start$`, draWakeStopPendingL1Args1)
	ctx.Step(`^a new wake-up of "([^"]*)" can start once that wake ends$`, draWakeStopPendingL1Args1)
	ctx.Step(`^the wake is not refused as "already running"$`, draWakeStopPendingL1Args0)
	ctx.Step(`^no fresh agent session is started for the stopped wake$`, draWakeStopPendingL1Args0)
	ctx.Step(`^a fresh agent session is started for that wake$`, draWakeStopPendingL1Args0)
	ctx.Step(`^the DRA's session record shows last result "([^"]*)", session "([^"]*)" and no last mode$`, draWakeStopPendingL1Args2)
	ctx.Step(`^the DRA's session record shows last result "([^"]*)" with no session id$`, draWakeStopPendingL1Args1)
	ctx.Step(`^the DRA's session record shows last result "([^"]*)"$`, draWakeStopPendingL1Args1)

	// L2: teardown-aware slot release
	ctx.Step(`^the stopped-wake teardown timeout is (\d+) seconds$`, draWakeStopPendingL2Int)
	ctx.Step(`^a wake-up of "([^"]*)" is running whose container teardown hangs$`, draWakeStopPendingL2Args1)
	ctx.Step(`^the user runs "cloche dra wake ([^"]*)" while teardown is still running$`, draWakeStopPendingL2Args1)
	ctx.Step(`^the new wake is refused as "already running"$`, draWakeStopPendingL2Args0)
	ctx.Step(`^the old container's teardown finishes, copying back its notes\.md$`, draWakeStopPendingL2Args0)
	ctx.Step(`^the teardown timeout expires while teardown is still hung$`, draWakeStopPendingL2Args0)
	ctx.Step(`^the DRA's session record shows last result "([^"]*)" for the stopped run$`, draWakeStopPendingL2Args1)
	ctx.Step(`^the user stopped that wake and a newer wake-up of "([^"]*)" started after the timeout$`, draWakeStopPendingL2Args1)
	ctx.Step(`^the newer wake has written its own notes\.md$`, draWakeStopPendingL2Args0)
	ctx.Step(`^the old wake's hung teardown finally finishes$`, draWakeStopPendingL2Args0)
	ctx.Step(`^the newer wake still holds the DRA's wake slot$`, draWakeStopPendingL2Args0)
	ctx.Step(`^the DRA's session record still names the newer wake's run$`, draWakeStopPendingL2Args0)
	ctx.Step(`^the DRA's notes\.md still holds the newer wake's notes$`, draWakeStopPendingL2Args0)
}

// pending: L1
func draWakeStopPendingL1Args0() error { return godog.ErrPending }

// pending: L1
func draWakeStopPendingL1Args1(string) error { return godog.ErrPending }

// pending: L1
func draWakeStopPendingL1Args2(string, string) error { return godog.ErrPending }

// pending: L2
func draWakeStopPendingL2Args0() error { return godog.ErrPending }

// pending: L2
func draWakeStopPendingL2Args1(string) error { return godog.ErrPending }

// pending: L2
func draWakeStopPendingL2Args2(string, string) error { return godog.ErrPending }

// pending: L2
func draWakeStopPendingL2Int(int) error { return godog.ErrPending }
