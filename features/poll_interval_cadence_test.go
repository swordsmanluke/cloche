package features_test

import (
	"context"
	"time"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initPollIntervalCadenceScenarios) }

// Validator steps (L1) and cadence steps (L2) run against the real
// PollCoordinator / PollStandalone with a fake clock and a fake poll script.
func initPollIntervalCadenceScenarios(ctx *godog.ScenarioContext) {
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		cadence = &cadenceWorld{tick: 10 * time.Second, interval: map[string]time.Duration{}}
		return c, nil
	})
	ctx.Step(`^the poll script never reports ready$`, func() error { return nil }) // the runner always reports pending
}
