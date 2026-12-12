package features_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initWindowsVetStrictScenarios) }

func initWindowsVetStrictScenarios(ctx *godog.ScenarioContext) {
	var (
		cmdOut     string
		cmdErr     error
		stepResult error
		stepRan    bool
	)
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		cmdOut, cmdErr, stepResult, stepRan = "", nil, nil, false
		return c, nil
	})
	run := func(args ...string) error {
		cmdOut, cmdErr = runInRepo([]string{"GOOS=windows", "GOARCH=amd64"}, "go", args...)
		return nil
	}
	exitZero := func(what string) error {
		if cmdErr != nil {
			return fmt.Errorf("%s did not exit 0: %v\n%s", what, cmdErr, cmdOut)
		}
		return nil
	}
	ctx.Step(`^"go vet \./features/ \./internal/adapters/agents/generic/" runs with GOOS=windows$`, func() error {
		return run("vet", "./features/", "./internal/adapters/agents/generic/")
	})
	ctx.Step(`^the vet command exits with status 0$`, func() error { return exitZero("vet") })
	ctx.Step(`^the vet command prints no diagnostics$`, func() error {
		if strings.TrimSpace(cmdOut) != "" {
			return fmt.Errorf("vet printed diagnostics:\n%s", cmdOut)
		}
		return nil
	})
	ctx.Step(`^"go build \./internal/adapters/web/" runs with GOOS=windows$`, func() error {
		return run("build", "./internal/adapters/web/")
	})
	ctx.Step(`^"go build \./internal/adapters/docker/" runs with GOOS=windows$`, func() error {
		return run("build", "./internal/adapters/docker/")
	})
	ctx.Step(`^the build command exits with status 0$`, func() error { return exitZero("build") })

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

	ctx.Step(`^the web and docker adapter package tests run on this platform$`, func() error {
		cmdOut, cmdErr = runInRepo(nil, "go", "test", "-count=1", "./internal/adapters/web/", "./internal/adapters/docker/")
		return nil
	})
	ctx.Step(`^the adapter package tests report ok$`, func() error {
		if cmdErr != nil {
			return fmt.Errorf("adapter tests failed: %v\n%s", cmdErr, cmdOut)
		}
		for _, p := range []string{"adapters/web", "adapters/docker"} {
			if !strings.Contains(cmdOut, "ok  \t") || !strings.Contains(cmdOut, p) {
				return fmt.Errorf("no ok line for %s:\n%s", p, cmdOut)
			}
		}
		return nil
	})
}
