package features_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initCancelTestMetaCleanupScenarios) }

func initCancelTestMetaCleanupScenarios(ctx *godog.ScenarioContext) {
	var grepOut, cancelFeature string

	repoRoot := func() (string, error) {
		out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
		return strings.TrimSpace(string(out)), err
	}

	ctx.Step(`^the maintainer searches tracked files for "([^"]*)"$`, func(needle string) error {
		root, err := repoRoot()
		if err != nil {
			return err
		}
		cmd := exec.Command("git", "grep", "-l", "-F", "-e", needle)
		cmd.Dir = root
		out, err := cmd.Output()
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			grepOut = ""
			return nil
		} else if err != nil {
			return err
		}
		// This scenario's own files name the string by necessity.
		var files []string
		for _, f := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if f != "" && f != "features/cancel_test_meta_cleanup.feature" && f != "features/cancel_test_meta_cleanup_test.go" {
				files = append(files, f)
			}
		}
		grepOut = strings.Join(files, "\n")
		return nil
	})
	ctx.Step(`^no tracked file mentions it$`, func() error {
		if grepOut != "" {
			return fmt.Errorf("tracked files still mention it:\n%s", grepOut)
		}
		return nil
	})
	ctx.Step(`^the maintainer reads the generic adapter cancel feature$`, func() error {
		root, err := repoRoot()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(filepath.Join(root, "features", "generic_adapter_cancel.feature"))
		cancelFeature = string(b)
		return err
	})
	ctx.Step(`^it has a scenario that cancels a step and checks its child processes are killed$`, func() error {
		return checkCancelKillsChildScenario(cancelFeature)
	})
}

// checkCancelKillsChildScenario verifies the feature text has the
// cancel-kills-child scenario followed by at least one step line.
func checkCancelKillsChildScenario(text string) error {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) != "Scenario: Cancelling kills child processes of the step" {
			continue
		}
		for _, n := range lines[i+1:] {
			t := strings.TrimSpace(n)
			if strings.HasPrefix(t, "Scenario") {
				break
			}
			for _, kw := range []string{"Given ", "When ", "Then ", "And ", "But "} {
				if strings.HasPrefix(t, kw) {
					return nil
				}
			}
		}
		return fmt.Errorf("the cancel-kills-child scenario has no steps")
	}
	return fmt.Errorf("generic_adapter_cancel.feature lost its cancel-kills-child scenario")
}
