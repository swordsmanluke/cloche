package features_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initCancelTestMetaTrimScenarios) }

func initCancelTestMetaTrimScenarios(ctx *godog.ScenarioContext) {
	var (
		files         map[string]string // meta cleanup feature + steps -> content
		featureText   string
		cancelFeature string
		hookFiles     []string
	)

	repoRoot := func() (string, error) {
		out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
		return strings.TrimSpace(string(out)), err
	}
	readRepo := func(rel string) (string, error) {
		root, err := repoRoot()
		if err != nil {
			return "", err
		}
		b, err := os.ReadFile(filepath.Join(root, rel))
		return string(b), err
	}
	forbid := func(what string, patterns ...string) error {
		for f, c := range files {
			for _, p := range patterns {
				if strings.Contains(c, p) {
					return fmt.Errorf("%s %s (found %q)", f, what, p)
				}
			}
		}
		return nil
	}

	ctx.Step(`^the maintainer reads the cancel test meta cleanup feature and its step definitions$`, func() error {
		files = map[string]string{}
		for _, f := range []string{"features/cancel_test_meta_cleanup.feature", "features/cancel_test_meta_cleanup_test.go"} {
			c, err := readRepo(f)
			if err != nil {
				return err
			}
			files[f] = c
		}
		return nil
	})
	ctx.Step(`^they never start a nested go test process$`, func() error {
		return forbid("starts a nested go test", `exec.Command("go"`, `"go", "test"`, "go test -count", "go test -v")
	})
	ctx.Step(`^they never parse go test output with a regular expression$`, func() error {
		return forbid("parses output with a regexp", `"regexp"`, "regexp.", "MustCompile")
	})
	ctx.Step(`^none of its scenarios inspect the removed cancel test deflake files$`, func() error {
		return forbid("inspects removed deflake files", "cancel_test_deflake")
	})

	ctx.Step(`^the maintainer reads the scenario names of the cancel test meta cleanup feature$`, func() error {
		c, err := readRepo("features/cancel_test_meta_cleanup.feature")
		featureText = c
		return err
	})
	ctx.Step(`^it has exactly a scenario that the pid file delay env hook is gone and a scenario that the generic adapter cancel feature keeps its cancel-kills-child scenario$`, func() error {
		var names []string
		for _, m := range regexp.MustCompile(`(?m)^\s*Scenario(?: Outline)?:\s*(.+?)\s*$`).FindAllStringSubmatch(featureText, -1) {
			names = append(names, m[1])
		}
		if len(names) != 2 {
			return fmt.Errorf("want exactly 2 scenarios, got %d: %q", len(names), names)
		}
		hook := strings.Contains(strings.ToLower(names[0]), "pid file delay") && strings.Contains(strings.ToLower(names[0]), "gone")
		cancel := strings.Contains(strings.ToLower(names[1]), "generic adapter cancel feature") && strings.Contains(strings.ToLower(names[1]), "cancel-kills-child")
		if !hook || !cancel {
			return fmt.Errorf("scenario names do not match the two expected checks: %q", names)
		}
		return nil
	})

	ctx.Step(`^the maintainer searches git tracked files for the pid file delay hook name outside the meta cleanup feature files$`, func() error {
		root, err := repoRoot()
		if err != nil {
			return err
		}
		needle := "CLOCHE_TEST_" + "PIDFILE_DELAY"
		cmd := exec.Command("git", "grep", "-l", "-F", "-e", needle)
		cmd.Dir = root
		out, err := cmd.Output()
		hookFiles = nil
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			return nil
		} else if err != nil {
			return err
		}
		for _, f := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			switch f {
			case "", "features/cancel_test_meta_cleanup.feature", "features/cancel_test_meta_cleanup_test.go",
				"features/cancel_test_meta_trim.feature", "features/cancel_test_meta_trim_test.go":
			default:
				hookFiles = append(hookFiles, f)
			}
		}
		return nil
	})
	ctx.Step(`^no tracked file outside those files contains the hook name$`, func() error {
		if len(hookFiles) > 0 {
			return fmt.Errorf("tracked files still contain the hook name: %v", hookFiles)
		}
		return nil
	})

	ctx.Step(`^the maintainer reads the generic adapter cancel feature$`, func() error {
		c, err := readRepo("features/generic_adapter_cancel.feature")
		cancelFeature = c
		return err
	})
	ctx.Step(`^it has a scenario that cancels a step and checks its child processes are killed$`, func() error {
		if !strings.Contains(cancelFeature, "Scenario: Cancelling kills child processes of the step") {
			return fmt.Errorf("generic_adapter_cancel.feature lost its cancel-kills-child scenario")
		}
		return nil
	})
}
