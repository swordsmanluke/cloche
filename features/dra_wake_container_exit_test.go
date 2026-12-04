package features_test

import "github.com/cucumber/godog"

// Step definitions for features/dra_wake_container_exit.feature (wrapped_cloche-02m).
//
// Every step is a pending stub naming the layer that implements it:
//   L1: container exits before the agent is ready (fake runtime, real pool,
//       executor, store and session file).
//   L2: container exits mid-step; Docker-backed checks via the real adapter.
//   L3: daemon restart settles interrupted wakes (session file, egress sweep).
// Steps shared by scenarios of several layers carry the lowest layer that
// must implement them.

func init() { registerScenarios(initDRAWakeContainerExitScenarios) }

func initDRAWakeContainerExitScenarios(ctx *godog.ScenarioContext) {
	// Given (L1)
	ctx.Step(`^a DRA "([^"]*)" whose agent container exits at once with code (\d+) printing "([^"]*)"$`, cxExitsAtOnce)
	ctx.Step(`^a wake of "([^"]*)" has ended failed because its container exited$`, cxWakeEndedFailed)
	ctx.Step(`^a DRA "([^"]*)" with stored session "([^"]*)" whose agent containers all exit at once with code (\d+)$`, cxResumeAndFreshExit)
	ctx.Step(`^a DRA "([^"]*)" whose agent container keeps running but never connects$`, cxNeverConnects)
	ctx.Step(`^the wait for a DRA agent to become ready is short$`, cxShortReadyWait)

	// Given (L2)
	ctx.Step(`^a DRA "([^"]*)" whose agent becomes ready and then exits with code (\d+) printing "([^"]*)" while its step is pending$`, cxExitsMidStep)
	ctx.Step(`^a DRA "([^"]*)" whose agent delivers result "([^"]*)" and then its container exits with code 0$`, cxExitsCleanly)
	ctx.Step(`^Docker is available for DRA wake container tests$`, cxDockerAvailable)
	ctx.Step(`^a DRA "([^"]*)" in real Docker whose agent container exits (at once|mid-step) with code (\d+)$`, cxRealDockerExits)

	// Given (L3)
	ctx.Step(`^a wake of DRA "([^"]*)" is running in the daemon$`, cxWakeRunningInDaemon)
	ctx.Step(`^the wake's agent container has stopped$`, cxAgentContainerStopped)
	ctx.Step(`^a DRA egress sidecar and network whose agent container is still running$`, cxLiveEgress)

	// When
	ctx.Step(`^the user wakes "([^"]*)" with cloche dra wake$`, cxUserWakes)
	ctx.Step(`^the daemon stops abruptly and starts again$`, cxDaemonRestart)

	// Then (L1)
	ctx.Step(`^the wake run ends as failed within a minute$`, cxRunFailedWithinMinute)
	ctx.Step(`^the wake run ends as failed$`, cxRunFailed)
	ctx.Step(`^the wake run's log contains "([^"]*)"$`, cxRunLogContains)
	ctx.Step(`^cloche dra list shows "([^"]*)" with last result "([^"]*)"$`, cxDRAListShows)
	ctx.Step(`^the wake's egress sidecar and docker network are removed$`, cxEgressRemoved)
	ctx.Step(`^the wake's stopped agent container is kept$`, cxAgentContainerKept)
	ctx.Step(`^the new wake of "([^"]*)" is accepted$`, cxNewWakeAccepted)
	ctx.Step(`^no egress sidecar or docker network of that wake remains$`, cxNoEgressRemains)

	// Then (L2)
	ctx.Step(`^the wake run ends as succeeded$`, cxRunSucceeded)
	ctx.Step(`^the wake run's log contains the container's last output lines$`, cxRunLogHasContainerTail)
	ctx.Step(`^docker ps -a shows no egress container for the wake run$`, cxDockerNoEgressContainer)
	ctx.Step(`^docker network ls shows no cloche-dra network for the wake run$`, cxDockerNoNetwork)

	// Then (L3)
	ctx.Step(`^the wake run is shown as failed by cloche status$`, cxStatusShowsFailed)
	ctx.Step(`^that egress sidecar and network still exist$`, cxLiveEgressKept)
}

// --- L1 ---

func cxExitsAtOnce(name string, code int, output string) error {
	return godog.ErrPending // pending: L1
}

func cxWakeEndedFailed(name string) error {
	return godog.ErrPending // pending: L1
}

func cxResumeAndFreshExit(name, session string, code int) error {
	return godog.ErrPending // pending: L1
}

func cxNeverConnects(name string) error {
	return godog.ErrPending // pending: L1
}

func cxShortReadyWait() error {
	return godog.ErrPending // pending: L1
}

func cxUserWakes(name string) error {
	return godog.ErrPending // pending: L1
}

func cxRunFailedWithinMinute() error {
	return godog.ErrPending // pending: L1
}

func cxRunFailed() error {
	return godog.ErrPending // pending: L1
}

func cxRunLogContains(text string) error {
	return godog.ErrPending // pending: L1
}

func cxDRAListShows(name, result string) error {
	return godog.ErrPending // pending: L1
}

func cxEgressRemoved() error {
	return godog.ErrPending // pending: L1
}

func cxAgentContainerKept() error {
	return godog.ErrPending // pending: L1
}

func cxNewWakeAccepted(name string) error {
	return godog.ErrPending // pending: L1
}

func cxNoEgressRemains() error {
	return godog.ErrPending // pending: L1
}

// --- L2 ---

func cxExitsMidStep(name string, code int, output string) error {
	return godog.ErrPending // pending: L2
}

func cxExitsCleanly(name, result string) error {
	return godog.ErrPending // pending: L2
}

func cxRunSucceeded() error {
	return godog.ErrPending // pending: L2
}

func cxDockerAvailable() error {
	return godog.ErrPending // pending: L2 (skip the scenario when Docker is unavailable)
}

func cxRealDockerExits(name, when string, code int) error {
	return godog.ErrPending // pending: L2
}

func cxRunLogHasContainerTail() error {
	return godog.ErrPending // pending: L2
}

func cxDockerNoEgressContainer() error {
	return godog.ErrPending // pending: L2
}

func cxDockerNoNetwork() error {
	return godog.ErrPending // pending: L2
}

// --- L3 ---

func cxWakeRunningInDaemon(name string) error {
	return godog.ErrPending // pending: L3
}

func cxAgentContainerStopped() error {
	return godog.ErrPending // pending: L3
}

func cxLiveEgress() error {
	return godog.ErrPending // pending: L3
}

func cxDaemonRestart() error {
	return godog.ErrPending // pending: L3
}

func cxStatusShowsFailed() error {
	return godog.ErrPending // pending: L3
}

func cxLiveEgressKept() error {
	return godog.ErrPending // pending: L3
}
