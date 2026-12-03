package features_test

import "github.com/cucumber/godog"

// Step definitions for dra_wake_container_exit.feature (wrapped_cloche-02m).
//
// All steps are pending stubs. L1 (wrapped_cloche-02m.1) implements the
// fake-runtime scenarios: early exit, ready timeout, success and cancel
// teardown. L2 (wrapped_cloche-02m.2) implements the mid-step exit scenarios and
// the @docker scenarios against the real docker adapter.

func init() { registerScenarios(initDRAWakeContainerExitScenarios) }

type draWakeExitCtx struct{}

// ─── Given ───────────────────────────────────────────────────────────────────

func (c *draWakeExitCtx) aDRAWhoseContainerExitsAtOnce(dra string, code int) error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) aDRAWhoseContainerPrintsAndExitsAtOnce(dra, output string, code int) error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) theHostNotesContain(file, text string) error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) aDRAWhoseContainerNeverBecomesReady(dra string) error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) aDRAWhoseWakeWillEndBy(dra, ending string) error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) aDRAWhoseAgentIsWorkingOnAStep(dra string) error {
	return godog.ErrPending // pending: L2
}

func (c *draWakeExitCtx) theAgentConnectionIsHeldOpen() error {
	return godog.ErrPending // pending: L2
}

func (c *draWakeExitCtx) dockerIsAvailable() error {
	return godog.ErrPending // pending: L2 (skip the scenario when Docker is unavailable)
}

func (c *draWakeExitCtx) aDRAWhoseContainerExitsWhen(dra string, code int, when string) error {
	return godog.ErrPending // pending: L2
}

// ─── When ────────────────────────────────────────────────────────────────────

func (c *draWakeExitCtx) theDRAIsWoken() error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) theWakesRunHasEnded() error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) theReadyTimeoutPasses() error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) theContainerPrintsAndExitsMidStep(output string, code int) error {
	return godog.ErrPending // pending: L2
}

func (c *draWakeExitCtx) theContainerExitsMidStep(code int) error {
	return godog.ErrPending // pending: L2
}

func (c *draWakeExitCtx) theAgentReportsAndExits(result string, code int) error {
	return godog.ErrPending // pending: L2
}

// ─── Then ────────────────────────────────────────────────────────────────────

func (c *draWakeExitCtx) theRunEndsAsWithin(status string, seconds int) error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) theRunEndsAs(status string) error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) theWakesStepEndsAs(result string) error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) clocheLogsContains(text string) error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) theSidecarHasBeenRemoved() error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) theNetworkHasBeenRemoved() error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) theAgentContainerIsKept() error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) draListShowsLastResult(result string) error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) sessionFileRecordsLastResult(result string) error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) aSecondWakeIsAccepted() error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) theHostNotesStillContain(file, text string) error {
	return godog.ErrPending // pending: L1
}

func (c *draWakeExitCtx) theStepEndsAsWithin(result string, seconds int) error {
	return godog.ErrPending // pending: L2
}

func (c *draWakeExitCtx) theStepEndsAs(result string) error {
	return godog.ErrPending // pending: L2
}

func (c *draWakeExitCtx) dockerPsListsNoEgressContainer() error {
	return godog.ErrPending // pending: L2
}

func (c *draWakeExitCtx) dockerNetworkLsListsNoNetwork() error {
	return godog.ErrPending // pending: L2
}

// ─── Scenario initializer ────────────────────────────────────────────────────

func initDRAWakeContainerExitScenarios(ctx *godog.ScenarioContext) {
	c := &draWakeExitCtx{}

	ctx.Step(`^a DRA "([^"]*)" whose agent container exits at once with code (\d+)$`, c.aDRAWhoseContainerExitsAtOnce)
	ctx.Step(`^a DRA "([^"]*)" whose agent container prints "([^"]*)" and exits at once with code (\d+)$`, c.aDRAWhoseContainerPrintsAndExitsAtOnce)
	ctx.Step(`^the host copy of the DRA's "([^"]*)" contains "([^"]*)"$`, c.theHostNotesContain)
	ctx.Step(`^a DRA "([^"]*)" whose agent container stays up but never becomes ready$`, c.aDRAWhoseContainerNeverBecomesReady)
	ctx.Step(`^a DRA "([^"]*)" whose wake will end by "([^"]*)"$`, c.aDRAWhoseWakeWillEndBy)
	ctx.Step(`^a DRA "([^"]*)" whose agent is ready and working on a step$`, c.aDRAWhoseAgentIsWorkingOnAStep)
	ctx.Step(`^the agent's connection to the daemon is held open by the egress sidecar$`, c.theAgentConnectionIsHeldOpen)
	ctx.Step(`^Docker is available$`, c.dockerIsAvailable)
	ctx.Step(`^a DRA "([^"]*)" whose agent container exits with code (\d+) "([^"]*)"$`, c.aDRAWhoseContainerExitsWhen)

	ctx.Step(`^the DRA is woken$`, c.theDRAIsWoken)
	ctx.Step(`^the wake's run has ended$`, c.theWakesRunHasEnded)
	ctx.Step(`^the agent ready timeout passes$`, c.theReadyTimeoutPasses)
	ctx.Step(`^the agent container prints "([^"]*)" and exits with code (\d+) before reporting a result$`, c.theContainerPrintsAndExitsMidStep)
	ctx.Step(`^the agent container exits with code (\d+) before reporting a result$`, c.theContainerExitsMidStep)
	ctx.Step(`^the agent reports the result "([^"]*)" and its container exits with code (\d+)$`, c.theAgentReportsAndExits)

	ctx.Step(`^the wake's run ends as "([^"]*)" within (\d+) seconds$`, c.theRunEndsAsWithin)
	ctx.Step(`^the wake's run ends as "([^"]*)"$`, c.theRunEndsAs)
	ctx.Step(`^the wake's step ends as "([^"]*)"$`, c.theWakesStepEndsAs)
	ctx.Step(`^"cloche logs" for the run contains "([^"]*)"$`, c.clocheLogsContains)
	ctx.Step(`^the run's egress sidecar has been removed$`, c.theSidecarHasBeenRemoved)
	ctx.Step(`^the run's docker network has been removed$`, c.theNetworkHasBeenRemoved)
	ctx.Step(`^the stopped agent container is kept for debugging$`, c.theAgentContainerIsKept)
	ctx.Step(`^"cloche dra list" shows the DRA's last result as "([^"]*)"$`, c.draListShowsLastResult)
	ctx.Step(`^the DRA session file records last_result "([^"]*)"$`, c.sessionFileRecordsLastResult)
	ctx.Step(`^a second wake of the DRA is accepted$`, c.aSecondWakeIsAccepted)
	ctx.Step(`^the host copy of "([^"]*)" still contains "([^"]*)"$`, c.theHostNotesStillContain)
	ctx.Step(`^the step ends as "([^"]*)" within (\d+) seconds$`, c.theStepEndsAsWithin)
	ctx.Step(`^the step ends as "([^"]*)"$`, c.theStepEndsAs)
	ctx.Step(`^"docker ps -a" lists no egress container for the run$`, c.dockerPsListsNoEgressContainer)
	ctx.Step(`^"docker network ls" lists no cloche-dra network for the run$`, c.dockerNetworkLsListsNoNetwork)
}
