package features_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initWindowsVetCleanScenarios) }

func runInRepo(env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = ".."
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func initWindowsVetCleanScenarios(ctx *godog.ScenarioContext) {
	var (
		target  string
		vetText string
		vetFail error

		projectDir, outsideDir string

		checkResult error
	)
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		target, vetText, vetFail = "", "", nil
		projectDir, outsideDir, checkResult = "", "", nil
		return c, nil
	})

	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		for _, d := range []string{projectDir, outsideDir} {
			if d != "" {
				_ = os.RemoveAll(d)
			}
		}
		return c, nil
	})

	ctx.Step(`^the windows vet target "([^"]*)"$`, func(t string) error { target = t; return nil })
	ctx.Step(`^go vet runs with GOOS=windows$`, func() error {
		vetText, vetFail = runInRepo([]string{"GOOS=windows", "GOARCH=amd64"}, "go", "vet", target)
		return nil
	})
	ctx.Step(`^vet exits successfully with no output$`, func() error {
		if vetFail != nil || strings.TrimSpace(vetText) != "" {
			return fmt.Errorf("vet of %s: err=%v output:\n%s", target, vetFail, vetText)
		}
		return nil
	})

	// The "vet succeeds" step must fail on any error, dependency errors included.
	ctx.Step(`^a vet run that failed with an error in a dependency package$`, func() error {
		vetText = "# github.com/example/dep\ndep/x.go:1:1: undefined: syscall.Kill\n"
		vetFail = fmt.Errorf("exit status 1")
		return nil
	})
	ctx.Step(`^the "vet succeeds" check evaluates the result$`, func() error {
		checkResult = evalVetSucceeds(target, vetText, vetFail)
		return nil
	})
	ctx.Step(`^the check fails and shows the vet output$`, func() error {
		if checkResult == nil {
			return fmt.Errorf("check passed despite a dependency vet error")
		}
		if !strings.Contains(checkResult.Error(), "undefined: syscall.Kill") {
			return fmt.Errorf("check error does not show the vet output: %v", checkResult)
		}
		return nil
	})

	// The disk probe is unexported in the web package, so exercise it through
	// that package's own tests, and check the Windows build's file set.
}

// evalEngineStatusTests is the unix "engine status is requested" check: the go
// test run must succeed and must actually have run tests.
func evalEngineStatusTests(out string, err error) error {
	if err != nil {
		return err
	}
	if strings.Contains(out, "no tests to run") {
		return fmt.Errorf("no tests ran: the -run pattern matched nothing:\n%s", out)
	}
	return nil
}

// evalVetSucceeds is the "vet succeeds" check: any vet error fails it.
func evalVetSucceeds(target, out string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("vet of %s failed:\n%s", target, out)
}
