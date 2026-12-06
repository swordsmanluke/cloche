package features_test

import (
	"context"

	"github.com/cucumber/godog"
)

// BDD contract for wrapped_cloche-8np: install-init-script.sh run under sudo
// must default PREFIX to the installing user's home, not /root.
//
//   L1 - shell test running the script as if under sudo (stubbed user_home,
//        fake unit dir and systemctl); fails on current code
//   L2 - PREFIX defaults to the installing user's home when run via sudo

func init() { registerScenarios(initInstallSudoHomeScenarios) }

func initInstallSudoHomeScenarios(ctx *godog.ScenarioContext) {
	ctx.Step(`^the install script is run via sudo by user "([^"]*)" whose home is a temporary directory$`, sudoHomeRunViaSudo)
	ctx.Step(`^the install script is run directly by user "([^"]*)" with no SUDO_USER$`, sudoHomeRunDirect)
	ctx.Step(`^the unit generator runs without PREFIX set$`, sudoHomeRunNoPrefix)
	ctx.Step(`^the unit generator runs with PREFIX set to a custom directory$`, sudoHomeRunCustomPrefix)
	ctx.Step(`^the generated unit has ExecStart pointing at (\w+)'s home "([^"]*)"$`, sudoHomeExecStartUnderHome)
	ctx.Step(`^the generated unit has ExecStart pointing at the custom directory's "([^"]*)"$`, sudoHomeExecStartUnderPrefix)
	ctx.Step(`^the generated unit mentions no path under "([^"]*)"$`, sudoHomeNoPathUnder)
	ctx.Step(`^the generated unit PATH starts with (\w+)'s home "([^"]*)"$`, sudoHomePathStartsWith)
	ctx.Step(`^nothing was written under "([^"]*)" and the real systemctl was not invoked$`, sudoHomeNothingTouched)
}

func sudoHomeRunViaSudo(context.Context, string) error { return godog.ErrPending } // pending: L1
func sudoHomeRunDirect(context.Context, string) error  { return godog.ErrPending } // pending: L1
func sudoHomeRunNoPrefix(context.Context) error        { return godog.ErrPending } // pending: L1
func sudoHomeRunCustomPrefix(context.Context) error    { return godog.ErrPending } // pending: L1
func sudoHomeExecStartUnderHome(context.Context, string, string) error {
	return godog.ErrPending // pending: L2
}
func sudoHomeExecStartUnderPrefix(context.Context, string) error { return godog.ErrPending } // pending: L2
func sudoHomeNoPathUnder(context.Context, string) error          { return godog.ErrPending } // pending: L2
func sudoHomePathStartsWith(context.Context, string, string) error {
	return godog.ErrPending // pending: L2
}
func sudoHomeNothingTouched(context.Context, string) error { return godog.ErrPending } // pending: L1
