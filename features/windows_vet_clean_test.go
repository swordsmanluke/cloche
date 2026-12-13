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
	)
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		target, vetText, vetFail = "", "", nil
		projectDir, outsideDir = "", ""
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

	// The disk probe is unexported in the web package, so exercise it through
	// that package's own tests, and check the Windows build's file set.
}
