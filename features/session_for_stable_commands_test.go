package features_test

import "github.com/cucumber/godog"

func init() { registerScenarios(initSessionForStableCommandsScenarios) }

// All steps are pending until the owning layer implements them:
// L1 = deterministic repro and root-cause note, L2 = fix and stability proof.
func initSessionForStableCommandsScenarios(ctx *godog.ScenarioContext) {
	ctx.Step(`^a container pool running on the fake docker$`, func() error { return godog.ErrPending })                                // pending: L1
	ctx.Step(`^a session is started 50 times in a row$`, func() error { return godog.ErrPending })                                     // pending: L1
	ctx.Step(`^every run recorded the same docker commands$`, func() error { return godog.ErrPending })                                // pending: L1
	ctx.Step(`^every run's commands include "([^"]*)" and "([^"]*)"$`, func(string, string) error { return godog.ErrPending })         // pending: L1
	ctx.Step(`^a session is started once with timing recording and once without$`, func() error { return godog.ErrPending })           // pending: L1
	ctx.Step(`^both starts recorded identical docker commands$`, func() error { return godog.ErrPending })                             // pending: L1
	ctx.Step(`^the agent\-ready notification is delivered before the session is requested$`, func() error { return godog.ErrPending }) // pending: L1
	ctx.Step(`^a session is requested$`, func() error { return godog.ErrPending })                                                     // pending: L1
	ctx.Step(`^the recorded docker commands include "([^"]*)" and "([^"]*)"$`, func(string, string) error { return godog.ErrPending }) // pending: L1
	ctx.Step(`^the agent\-ready notification is delivered after the session is requested$`, func() error { return godog.ErrPending })  // pending: L1
	ctx.Step(`^the flaky ordering is forced by a deterministic hook$`, func() error { return godog.ErrPending })                       // pending: L1
	ctx.Step(`^the session\-commands check runs against the unfixed ordering$`, func() error { return godog.ErrPending })              // pending: L1
	ctx.Step(`^the check fails because "([^"]*)" and "([^"]*)" are missing$`, func(string, string) error { return godog.ErrPending })  // pending: L1
	ctx.Step(`^the reproduction has run$`, func() error { return godog.ErrPending })                                                   // pending: L1
	ctx.Step(`^the bead notes name the exact racing goroutines$`, func() error { return godog.ErrPending })                            // pending: L1
	ctx.Step(`^the notes state whether the bug is in the test or in the pool$`, func() error { return godog.ErrPending })              // pending: L1
	ctx.Step(`^the fix is applied$`, func() error { return godog.ErrPending })                                                         // pending: L2
	ctx.Step(`^the session\-commands check runs 500 times with the race detector$`, func() error { return godog.ErrPending })          // pending: L2
	ctx.Step(`^every run passes$`, func() error { return godog.ErrPending })                                                           // pending: L2
	ctx.Step(`^the full docker package test suite runs repeatedly$`, func() error { return godog.ErrPending })                         // pending: L2
	ctx.Step(`^a session is started on the fake docker$`, func() error { return godog.ErrPending })                                    // pending: L2
	ctx.Step(`^the recorded docker commands match those issued before the fix$`, func() error { return godog.ErrPending })             // pending: L2
}
