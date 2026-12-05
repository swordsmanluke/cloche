package features_test

import "github.com/cucumber/godog"

// Step definitions for features/dra_wake_container_exit.feature
// (wrapped_cloche-02m). All steps are pending stubs; each names the layer
// that replaces it with a real step:
//
//   L1: container exits before the agent is ready (fake runtime, exit 97).
//   L2: container exits mid-step, clean exit after a result, real Docker.
//   L3: daemon restart settles interrupted wakes and sweeps egress resources.
//
// Some steps are shared across layers (e.g. "the wake run ends failed within a
// minute"); they carry the lowest layer that must make them real.

func init() { registerScenarios(initDRAWakeContainerExitScenarios) }

func initDRAWakeContainerExitScenarios(ctx *godog.ScenarioContext) {
	// --- Given (L1) ---
	ctx.Step(`^a DRA "([^"]*)" whose wake container exits at once with code (\d+) and last line "([^"]*)"$`,
		func(name string, code int, line string) error {
			return godog.ErrPending // pending: L1
		})
	ctx.Step(`^a DRA "([^"]*)" with stored session "([^"]*)" whose wake containers all exit at once with code (\d+)$`,
		func(name, session string, code int) error {
			return godog.ErrPending // pending: L1
		})
	ctx.Step(`^the DRA "([^"]*)" has host notes "([^"]*)"$`,
		func(name, notes string) error {
			return godog.ErrPending // pending: L1
		})

	// --- Given (L2) ---
	ctx.Step(`^a DRA "([^"]*)" whose wake agent becomes ready and then its container exits with code (\d+) and last line "([^"]*)" mid-step$`,
		func(name string, code int, line string) error {
			return godog.ErrPending // pending: L2
		})
	ctx.Step(`^a DRA "([^"]*)" whose wake agent delivers result "([^"]*)" and then its container exits with code (\d+)$`,
		func(name, result string, code int) error {
			return godog.ErrPending // pending: L2
		})
	ctx.Step(`^Docker is available for DRA wake containers$`, func() error {
		return godog.ErrPending // pending: L2 (skip the scenario when Docker is unavailable)
	})
	ctx.Step(`^a DRA "([^"]*)" whose real agent container exits at once with code (\d+)$`,
		func(name string, code int) error {
			return godog.ErrPending // pending: L2
		})

	// --- Given (L3) ---
	ctx.Step(`^a DRA "([^"]*)" whose wake is running when the daemon stops$`,
		func(name string) error {
			return godog.ErrPending // pending: L3
		})
	ctx.Step(`^the interrupted wake's agent container has stopped$`, func() error {
		return godog.ErrPending // pending: L3
	})
	ctx.Step(`^a DRA egress sidecar and network whose agent container is still running$`, func() error {
		return godog.ErrPending // pending: L3
	})

	// --- When ---
	ctx.Step(`^the user runs "cloche dra wake ([^"]*)"$`, func(name string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the daemon starts again$`, func() error {
		return godog.ErrPending // pending: L3
	})

	// --- Then ---
	ctx.Step(`^the wake run ends failed within a minute$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the wake run ends succeeded$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the wake's run log contains "([^"]*)"$`, func(text string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^"cloche dra list" shows "([^"]*)" with last result "([^"]*)"$`,
		func(name, result string) error {
			return godog.ErrPending // pending: L1
		})
	ctx.Step(`^the wake's egress sidecar has been removed$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the wake's docker network has been removed$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the wake's stopped agent container is kept$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^no egress sidecar or docker network of that wake remains$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the DRA "([^"]*)" still has host notes "([^"]*)"$`,
		func(name, notes string) error {
			return godog.ErrPending // pending: L1
		})
	ctx.Step(`^running "cloche dra wake ([^"]*)" again is accepted$`, func(name string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^docker lists no egress container or network for the wake's run$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^that egress sidecar and network are still present$`, func() error {
		return godog.ErrPending // pending: L3
	})
}
