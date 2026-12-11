package features_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cucumber/godog"
)

// Step definitions for docker_runtime_tests.feature.
//
// A step whose precondition cannot be met (no Docker daemon, image not built)
// returns godog.ErrSkip, so its scenario is never reported as passed.

func init() { registerScenarios(initDockerRuntimeTestsScenarios) }

// wholeSuiteEnv opts in to the whole-suite scenario. It is off by default: that
// run includes this package, and nested in `go test ./...` it would outlast the
// package's 10 minute timeout.
const wholeSuiteEnv = "CLOCHE_TEST_WHOLE_SUITE"

var draContainerTests = []string{
	"TestDRAImage_HasNoBuildTools",
	"TestLockedContainer_ProjectWriteFails",
	"TestDRAWake_ReachesHTTPAPIThroughSidecar",
	"TestDRAWake_LeavesNoNetworkBehind",
}

var containerRuntimeTests = []string{
	"TestDockerRuntime_StartAndStop",
	"TestDockerRuntime_Wait",
	"TestDockerRuntime_ContainerSize",
	"TestDockerRuntime_FilesPresent",
}

// dockerRuntimeTestsWorld is one scenario's `go test` run.
type dockerRuntimeTestsWorld struct {
	env      []string // overrides for the go test process
	tmp      string
	output   string
	suiteErr error // result of the whole-suite run
}

func (w *dockerRuntimeTestsWorld) daemonAvailable() error {
	if exec.Command("docker", "info").Run() != nil {
		return godog.ErrSkip
	}
	return nil
}

// noDaemon points the docker CLI at a socket nothing listens on.
func (w *dockerRuntimeTestsWorld) noDaemon() error {
	w.env = append(w.env, "DOCKER_HOST=unix:///nonexistent/docker.sock", "DOCKER_CONTEXT=")
	return nil
}

func (w *dockerRuntimeTestsWorld) imageBuilt(image string) error {
	if exec.Command("docker", "image", "inspect", image).Run() != nil {
		return godog.ErrSkip
	}
	return nil
}

// imageNotBuilt hides image from the test run with a docker wrapper on PATH, so
// the developer's real image is left alone.
func (w *dockerRuntimeTestsWorld) imageNotBuilt(image string) error {
	docker, err := exec.LookPath("docker")
	if err != nil {
		return godog.ErrSkip
	}
	if w.tmp, err = os.MkdirTemp("", "cloche-noimage-"); err != nil {
		return err
	}
	script := fmt.Sprintf("#!/bin/sh\n[ \"$1 $2 $3\" = \"image inspect %s\" ] && exit 1\nexec '%s' \"$@\"\n", image, docker)
	w.env = append(w.env, "PATH="+w.tmp+string(os.PathListSeparator)+os.Getenv("PATH"))
	return os.WriteFile(filepath.Join(w.tmp, "docker"), []byte(script), 0o755)
}

func (w *dockerRuntimeTestsWorld) goTest(pattern string) error {
	cmd := exec.Command("go", "test", "-count=1", "-v", "-run", pattern, "./internal/adapters/docker")
	cmd.Dir = ".."
	cmd.Env = append(os.Environ(), w.env...)
	out, err := cmd.CombinedOutput()
	w.output = string(out)
	if err != nil {
		return fmt.Errorf("go test: %w\n%s", err, out)
	}
	return nil
}

func (w *dockerRuntimeTestsWorld) reported(result, name string) error {
	if !strings.Contains(w.output, "--- "+result+": "+name+" (") {
		return fmt.Errorf("%s was not reported as %s:\n%s", name, result, w.output)
	}
	return nil
}

// wholeSuite runs `go test ./...`, leaving the verdict to the Then steps.
func (w *dockerRuntimeTestsWorld) wholeSuite() error {
	if os.Getenv(wholeSuiteEnv) != "1" {
		return godog.ErrSkip
	}
	cmd := exec.Command("go", "test", "-count=1", "-v", "-timeout", "30m", "./...")
	cmd.Dir = ".."
	// Cleared in the child, so the suite does not run itself again.
	cmd.Env = append(os.Environ(), wholeSuiteEnv+"=")
	out, err := cmd.CombinedOutput()
	w.output, w.suiteErr = string(out), err
	return nil
}

// failureLines picks the failed tests and packages out of go test -v output,
// which for the whole suite is too long to quote.
func failureLines(output string) string {
	var failed []string
	for line := range strings.Lines(output) {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "--- FAIL") || strings.HasPrefix(trimmed, "FAIL") || strings.HasPrefix(trimmed, "panic:") {
			failed = append(failed, line)
		}
	}
	return strings.Join(failed, "")
}

// testOutput is what go test -v printed while running name.
func (w *dockerRuntimeTestsWorld) testOutput(name string) string {
	_, rest, _ := strings.Cut(w.output, "=== RUN   "+name+"\n")
	log, _, _ := strings.Cut(rest, "--- ")
	return log
}

func initDockerRuntimeTestsScenarios(ctx *godog.ScenarioContext) {
	w := &dockerRuntimeTestsWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		err := os.RemoveAll(w.tmp) // no-op when no scenario step made one
		*w = dockerRuntimeTestsWorld{}
		return c, err
	})

	ctx.Step(`^a Docker daemon is available$`, w.daemonAvailable)
	ctx.Step(`^no Docker daemon is available$`, w.noDaemon)
	ctx.Step(`^the image "(cloche-base:latest)" is built$`, w.imageBuilt)
	ctx.Step(`^the image "(cloche-base:latest)" is not built$`, w.imageNotBuilt)
	ctx.Step(`^the developer runs the container runtime tests$`, func() error {
		return w.goTest("^TestDockerRuntime_")
	})
	ctx.Step(`^the developer runs the test "(TestDockerRuntime_\w+)"$`, func(name string) error {
		return w.goTest("^" + name + "$")
	})
	ctx.Step(`^each of these tests is reported as passed:$`, func(table *godog.Table) error {
		for _, row := range table.Rows {
			if err := w.reported("PASS", row.Cells[0].Value); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^the test passes after finding the committed file in "([^"]*)"$`, func(dir string) error {
		const name = "TestDockerRuntime_FilesPresent"
		if !strings.Contains(w.testOutput(name), "found the committed testfile.txt in "+dir) {
			return fmt.Errorf("%s did not find the committed file:\n%s", name, w.output)
		}
		return w.reported("PASS", name)
	})
	ctx.Step(`^each container runtime test is reported as skipped$`, func() error {
		for _, name := range containerRuntimeTests {
			if err := w.reported("SKIP", name); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^each skip message names "([^"]*)"$`, func(want string) error {
		for _, name := range containerRuntimeTests {
			if !strings.Contains(w.testOutput(name), want) {
				return fmt.Errorf("skip message of %s does not name %q:\n%s", name, want, w.output)
			}
		}
		return nil
	})
	// Whether the image is current cannot be read off it; a stale one fails the
	// tests themselves.
	ctx.Step(`^the image "(cloche-dra:latest)" has been rebuilt from the current source$`, w.imageBuilt)
	ctx.Step(`^the developer runs the DRA container tests$`, func() error {
		return w.goTest("^(" + strings.Join(draContainerTests, "|") + ")$")
	})
	ctx.Step(`^the developer runs the whole test suite$`, w.wholeSuite)
	ctx.Step(`^the test run succeeds$`, func() error {
		if w.suiteErr != nil {
			return fmt.Errorf("go test ./...: %w\n%s", w.suiteErr, failureLines(w.output))
		}
		return nil
	})
	ctx.Step(`^none of the container runtime or DRA container tests is skipped$`, func() error {
		for _, name := range slices.Concat(containerRuntimeTests, draContainerTests) {
			if err := w.reported("PASS", name); err != nil {
				return err
			}
		}
		return nil
	})
}
