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

func init() { registerScenarios(initCancelTestMetaTrimRemovalScenarios) }

func initCancelTestMetaTrimRemovalScenarios(ctx *godog.ScenarioContext) {
	var (
		tracked []string
		runOut  string
		runErr  error
	)

	repoRoot := func() (string, error) {
		out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
		return strings.TrimSpace(string(out)), err
	}
	notTracked := func(name string) error {
		for _, f := range tracked {
			if f == name {
				return fmt.Errorf("%s is still tracked", name)
			}
		}
		return nil
	}

	ctx.Step(`^the reviewer lists the files tracked by git under features$`, func() error {
		root, err := repoRoot()
		if err != nil {
			return err
		}
		cmd := exec.Command("git", "ls-files", "features")
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			return err
		}
		tracked = strings.Fields(string(out))
		if len(tracked) == 0 {
			return fmt.Errorf("git lists no files under features")
		}
		return nil
	})
	ctx.Step(`^the meta trim feature file is not among them$`, func() error {
		return notTracked("features/cancel_test_meta_trim.feature")
	})
	ctx.Step(`^the meta trim step definitions file is not among them$`, func() error {
		return notTracked("features/cancel_test_meta_trim_test.go")
	})

	ctx.Step(`^the reviewer runs the cancel test meta cleanup feature on its own$`, func() error {
		root, err := repoRoot()
		if err != nil {
			return err
		}
		cmd := exec.Command("go", "test", ".", "-v", "-count=1")
		cmd.Dir = filepath.Join(root, "features")
		cmd.Env = append(os.Environ(), "CLOCHE_FEATURES=cancel_test_meta_cleanup.feature")
		out, err := cmd.CombinedOutput()
		runOut, runErr = regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(string(out), ""), err
		return nil
	})
	ctx.Step(`^every step of it is defined$`, func() error {
		if strings.Contains(runOut, "undefined") {
			return fmt.Errorf("cleanup feature has undefined steps:\n%s", runOut)
		}
		return nil
	})
	ctx.Step(`^none of its scenarios is reported as undefined$`, func() error {
		if !regexp.MustCompile(`\d+ scenarios?`).MatchString(runOut) {
			return fmt.Errorf("no scenario summary in output:\n%s", runOut)
		}
		if regexp.MustCompile(`\d+ undefined`).MatchString(runOut) {
			return fmt.Errorf("scenarios reported undefined:\n%s", runOut)
		}
		return nil
	})
	ctx.Step(`^its scenarios pass$`, func() error {
		if runErr != nil {
			return fmt.Errorf("cleanup feature failed: %v\n%s", runErr, runOut)
		}
		m := regexp.MustCompile(`(\d+) scenarios? \((\d+) passed\)`).FindStringSubmatch(runOut)
		if m == nil || m[1] != m[2] {
			return fmt.Errorf("not all scenarios passed:\n%s", runOut)
		}
		return nil
	})
	ctx.Step(`^the generic adapter cancel feature still has a scenario that cancels a step and kills its child processes$`, func() error {
		root, err := repoRoot()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(filepath.Join(root, "features", "generic_adapter_cancel.feature"))
		if err != nil {
			return err
		}
		return checkCancelKillsChildScenario(string(b))
	})
}
