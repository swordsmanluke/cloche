package features_test

import "github.com/cucumber/godog"

// Step definitions for features/dra_wake_network_cleanup.feature
// (wrapped_cloche-4qt). All steps are pending until the layer named in each
// comment implements them.

func init() { registerScenarios(initDRAWakeNetworkCleanupScenarios) }

func initDRAWakeNetworkCleanupScenarios(ctx *godog.ScenarioContext) {
	ctx.Step(`^Docker and the DRA wake image are available$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^Docker or the DRA wake image is not available$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the cloche-dra-drawake networks present before the test are recorded$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^a wake path leaves a cloche-dra-drawake network behind$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^a DRA wake is started and then closed$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a DRA wake fails to start$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a DRA wake is started, its container is stopped and the wake is closed$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a DRA wake is started and closed twice in a row$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the leak check runs$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^no new cloche-dra-drawake network remains$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the failure lists the leaked network names$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the failure names the path that leaked, "normal Close" or "failed Start"$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the test is skipped rather than failed$`, func() error {
		return godog.ErrPending // pending: L1
	})
}
