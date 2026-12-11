package features_test

import "github.com/cucumber/godog"

func init() { registerScenarios(initConsoleRemovalScenarios) }

// Step definitions for console_removal.feature, split by the layer that
// implemented them. Both layers share one sweptWorld.
func initConsoleRemovalScenarios(ctx *godog.ScenarioContext) {
	w := &sweptWorld{}
	initConsoleRemovalL1Scenarios(ctx, w)
	initConsoleRemovalL2Scenarios(ctx, w)
}
