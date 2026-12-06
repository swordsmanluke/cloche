package features_test

import "github.com/cucumber/godog"

func init() { registerScenarios(initContainerStartTimingsScenarios) }

// Every step is pending until the layer that owns it lands.
func initContainerStartTimingsScenarios(ctx *godog.ScenarioContext) {
	ctx.Step(`^a finished run whose container started normally$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the user views the run's metrics$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^a \"container start\-up\" section lists one start$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the start is labelled as a normal start$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the phases appear in order: snapshot, freshness, create, copy, overrides/auth, start, running check, AgentReady$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^every phase shows a duration$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the start\-up section has no \"egress\" phase$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^a finished run whose container started in locked DRA mode$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the start is labelled as a locked start$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the \"egress\" phase appears after \"freshness\" and before \"create\"$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^a finished run that started two containers$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the \"container start\-up\" section lists two separate starts$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^a finished run recorded before start\-up timings existed$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^no \"container start\-up\" section is shown$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the metrics view succeeds without error$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^a run whose container is started through the Docker start path$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the run finishes and the user later views its metrics$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the phase durations shown come from the recorded start, not placeholder data$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a run whose container is started with a controlled clock$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the start completes$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^each phase's duration equals the time that phase took on the controlled clock$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the recorded phases are in start\-up order$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a run whose container start fails during the copy phase$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the phases up to and including \"copy\" are shown with durations$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the phases after \"copy\" are not shown$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a run whose container is started with timing recording enabled$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the copied files, mounts and locked settle window are identical to a start without timing$`, func() error {
		return godog.ErrPending // pending: L2
	})
}
