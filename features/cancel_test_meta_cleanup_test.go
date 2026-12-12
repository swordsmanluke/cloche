package features_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initCancelTestMetaCleanupScenarios) }

func initCancelTestMetaCleanupScenarios(ctx *godog.ScenarioContext) {
	var (
		grepOut  string
		runOut   string
		runErr   error
		deflakes = map[string]string{} // existing deflake feature files -> content
	)

	repoRoot := func() (string, error) {
		out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
		return strings.TrimSpace(string(out)), err
	}
	runGoTest := func(args ...string) error {
		root, err := repoRoot()
		if err != nil {
			return err
		}
		cmd := exec.Command("go", append([]string{"test"}, args...)...)
		cmd.Dir = root
		// Run with no environment hook: strip any pid file delay variable.
		for _, e := range os.Environ() {
			if !strings.HasPrefix(e, "CLOCHE_TEST_"+"PIDFILE_DELAY=") {
				cmd.Env = append(cmd.Env, e)
			}
		}
		var buf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &buf, &buf
		runErr = cmd.Run()
		runOut = buf.String()
		return nil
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
		grepOut = strings.TrimSpace(string(out))
		// This scenario's own feature file names the string by necessity.
		var files []string
		for _, f := range strings.Split(grepOut, "\n") {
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

	ctx.Step(`^the maintainer runs the CancelKillsBackgroundChild test verbosely with no environment hook$`, func() error {
		return runGoTest("-count=1", "-v", "-run", "CancelKillsBackgroundChild", "./internal/adapters/agents/generic/")
	})
	ctx.Step(`^the maintainer runs the CancelKillsBackgroundChild test 20 times with no environment hook$`, func() error {
		return runGoTest("-count=20", "-run", "CancelKillsBackgroundChild", "./internal/adapters/agents/generic/")
	})
	ctx.Step(`^the run passes$`, func() error {
		if runErr != nil {
			return fmt.Errorf("go test failed: %v\n%s", runErr, runOut)
		}
		if !regexp.MustCompile(`(?m)^ok\s`).MatchString(runOut) {
			return fmt.Errorf("no ok line in output:\n%s", runOut)
		}
		return nil
	})
	ctx.Step(`^the output shows one passing subtest with no delay and one with a 1s delay$`, func() error {
		re := regexp.MustCompile(`(?m)^\s+--- PASS: TestGenericAdapter_CancelKillsBackgroundChild/(\S+)`)
		m := re.FindAllStringSubmatch(runOut, -1)
		if len(m) != 2 {
			return fmt.Errorf("want exactly 2 passing subtests, got %d:\n%s", len(m), runOut)
		}
		var none, oneSec bool
		for _, s := range m {
			n := strings.ToLower(s[1])
			switch {
			case strings.Contains(n, "1s"):
				oneSec = true
			case strings.Contains(n, "no") && strings.Contains(n, "delay"):
				none = true
			}
		}
		if !none || !oneSec {
			return fmt.Errorf("subtests do not cover no delay and 1s delay:\n%s", runOut)
		}
		return nil
	})

	ctx.Step(`^the maintainer reads the cancel test deflake feature and its step definitions$`, func() error {
		root, err := repoRoot()
		if err != nil {
			return err
		}
		deflakes = map[string]string{}
		for _, f := range []string{"features/cancel_test_deflake.feature", "features/cancel_test_deflake_test.go"} {
			b, err := os.ReadFile(filepath.Join(root, f))
			if os.IsNotExist(err) {
				continue // removed entirely: nothing left to violate the rules
			}
			if err != nil {
				return err
			}
			deflakes[f] = string(b)
		}
		return nil
	})
	forbid := func(what string, patterns ...string) error {
		for f, c := range deflakes {
			for _, p := range patterns {
				if strings.Contains(c, p) {
					return fmt.Errorf("%s %s (found %q)", f, what, p)
				}
			}
		}
		return nil
	}
	ctx.Step(`^they do not read generic_cancel_test.go source text$`, func() error {
		return forbid("reads test source", "generic_cancel_test.go", "cancelTestFile", "ReadFile(filepath.Join(root")
	})
	ctx.Step(`^they do not shell out to a nested go test$`, func() error {
		return forbid("shells out to go test", `exec.Command("go"`, `"go", "test"`, "go test -count")
	})
	ctx.Step(`^it has no scenario that cancels a step and checks the background child is gone$`, func() error {
		return forbid("has the duplicate cancel scenario", "background child process is no longer running", "Cancelling still kills the background child")
	})
	ctx.Step(`^the generic adapter cancel feature still has that scenario$`, func() error {
		root, err := repoRoot()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(filepath.Join(root, "features/generic_adapter_cancel.feature"))
		if err != nil {
			return err
		}
		if !strings.Contains(string(b), "Scenario: Cancelling kills child processes of the step") {
			return fmt.Errorf("generic_adapter_cancel.feature lost its cancel-kills-child scenario")
		}
		return nil
	})
}
