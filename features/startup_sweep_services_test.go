package features_test

// Step definitions for startup_sweep_services.feature
// (wrapped_cloche-r02: startup sweep for orphaned services and networks).
// Every step is pending until the named layer implements it.

import "github.com/cucumber/godog"

func init() { registerScenarios(initStartupSweepServicesScenarios) }

func initStartupSweepServicesScenarios(ctx *godog.ScenarioContext) {
	ctx.Step(`^attempt\ "([^"]*)"\ has\ service\ containers\ "([^"]*)"\ and\ "([^"]*)"\ and\ an\ empty\ network$`, func(_ string, _ string, _ string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^attempt\ "([^"]*)"\ is\ not\ running\ in\ the\ store$`, func(_ string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^cloched\ starts\ up$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the\ services\ of\ attempt\ "([^"]*)"\ are\ removed$`, func(_ string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the\ network\ of\ attempt\ "([^"]*)"\ is\ removed$`, func(_ string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the\ sweep\ startup\ output\ contains\ "([^"]*)"$`, func(_ string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^attempt\ "([^"]*)"\ has\ service\ containers\ "([^"]*)"\ and\ an\ empty\ network$`, func(_ string, _ string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^attempt\ "([^"]*)"\ is\ running\ in\ the\ store$`, func(_ string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the\ services\ of\ attempt\ "([^"]*)"\ survive$`, func(_ string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the\ network\ of\ attempt\ "([^"]*)"\ survives$`, func(_ string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^attempt\ "([^"]*)"\ has\ service\ containers\ "([^"]*)"\ labelled\ keep=true\ and\ an\ empty\ network$`, func(_ string, _ string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^attempt\ "([^"]*)"\ has\ service\ containers\ "([^"]*)"\ and\ a\ network\ with\ a\ stopped\ agent\ container\ attached$`, func(_ string, _ string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^removing\ containers\ of\ attempt\ "([^"]*)"\ fails$`, func(_ string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the\ sweep\ startup\ output\ warns\ "([^"]*)"$`, func(_ string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^Docker\ cannot\ list\ containers$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^cloched\ finishes\ starting\ up$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^no\ labelled\ containers\ or\ networks\ exist$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the\ sweep\ startup\ output\ does\ not\ mention\ orphaned\ attempts$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the\ store\ has\ attempt\ "([^"]*)"\ left\ running\ by\ the\ previous\ daemon$`, func(_ string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^attempt\ "([^"]*)"\ has\ service\ containers\ "([^"]*)"\ and\ an\ empty\ network\ in\ Docker$`, func(_ string, _ string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^cloched\ starts\ up\ against\ the\ Docker\ CLI$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^attempt\ "([^"]*)"\ is\ failed\ in\ the\ store$`, func(_ string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^Docker\ holds\ a\ kept\ service\ of\ an\ orphaned\ attempt\ "([^"]*)"$`, func(_ string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^Docker\ holds\ a\ network\ of\ orphaned\ attempt\ "([^"]*)"\ with\ a\ stopped\ agent\ container\ attached$`, func(_ string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ kept\ service\ of\ attempt\ "([^"]*)"\ survives$`, func(_ string) error {
		return godog.ErrPending // pending: L1
	})
}
