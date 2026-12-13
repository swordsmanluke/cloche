package features_test

import (
	"context"
	"fmt"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initWindowsVetStrictScenarios) }

func initWindowsVetStrictScenarios(ctx *godog.ScenarioContext) {
	var (
		stepResult error
		stepRan    bool
	)
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		stepResult, stepRan = nil, false
		return c, nil
	})

	ctx.Step(`^the coverage test's windows vet step$`, func() error { return nil })
	ctx.Step(`^vet output has a package header line or "undefined: syscall" but the exit status is non-zero$`, func() error {
		stepRan = true
		stepResult = evalVetSucceeds("./x/", "# github.com/x/y\nx.go:1: undefined: syscall\n", fmt.Errorf("exit status 1"))
		return nil
	})
	ctx.Step(`^the vet step reports a failure$`, func() error {
		if !stepRan || stepResult == nil {
			return fmt.Errorf("vet step passed despite non-zero exit")
		}
		return nil
	})
	ctx.Step(`^the step no longer accepts output only because it contains "# github.com/" or "undefined: syscall"$`, func() error {
		// Output with those markers but a zero exit is fine; a non-zero exit is
		// never rescued by the markers (checked above, for each marker alone).
		for _, out := range []string{"# github.com/x/y\n", "undefined: syscall\n"} {
			if evalVetSucceeds("./x/", out, fmt.Errorf("exit status 1")) == nil {
				return fmt.Errorf("output %q accepted despite non-zero exit", out)
			}
		}
		return nil
	})

}
