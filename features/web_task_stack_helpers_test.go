package features_test

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/cucumber/godog"
)

// Step definitions for web_task_stack_helpers.feature.
//
// The helpers are covered by Go tests in internal/adapters/web. A scenario's
// "helper tests ... run" step runs those tests with `go test -v`, and its Then
// steps require the named subtests to be reported as passed.

func init() { registerScenarios(initWebTaskStackHelpersScenarios) }

const webHelpersPkg = "./internal/adapters/web"

type webTaskStackHelpersWorld struct {
	top    string // top-level test covering the scenario's helper
	output string
}

func (w *webTaskStackHelpersWorld) given(top string) func() error {
	return func() error { w.top = top; return nil }
}

func (w *webTaskStackHelpersWorld) runTests(top string) func() error {
	return func() error {
		if w.top != top {
			return fmt.Errorf("scenario set up %q, but is running the tests of %q", w.top, top)
		}
		cmd := exec.Command("go", "test", "-count=1", "-v", "-run", "^"+top+"$", webHelpersPkg)
		cmd.Dir = ".."
		out, err := cmd.CombinedOutput()
		w.output = string(out)
		if err != nil {
			return fmt.Errorf("go test %s: %w\n%s", top, err, out)
		}
		return nil
	}
}

// passed requires every named subtest (or the test itself, for "") to pass.
func (w *webTaskStackHelpersWorld) passed(subs ...string) func() error {
	return func() error {
		if w.output == "" {
			return fmt.Errorf("the helper tests were not run")
		}
		for _, sub := range subs {
			name := w.top
			if sub != "" {
				name += "/" + strings.ReplaceAll(sub, " ", "_")
			}
			if !strings.Contains(w.output, "--- PASS: "+name+" (") {
				return fmt.Errorf("%s was not reported as passed:\n%s", name, w.output)
			}
		}
		return nil
	}
}

func initWebTaskStackHelpersScenarios(ctx *godog.ScenarioContext) {
	w := &webTaskStackHelpersWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = webTaskStackHelpersWorld{}
		return c, nil
	})

	const (
		attempt = "TestAttemptNumber"
		title   = "TestTaskDisplayTitle"
		repos   = "TestRunRepositories"
		lookup  = "TestRepositoriesForRun"
		start   = "TestRunStartTime"
		step    = "TestCurrentStepStart"
	)

	ctx.Step(`^a task with two attempts and a run belonging to the second$`, w.given(attempt))
	ctx.Step(`^an ad-hoc run with no task record$`, w.given(attempt))
	ctx.Step(`^a task with a title and a run carrying a different task title$`, w.given(title))
	ctx.Step(`^a run with no task record and a stored task title$`, w.given(title))
	ctx.Step(`^a run attributed to several repositories$`, w.given(repos))
	ctx.Step(`^a legacy run that has only the single repository field set$`, w.given(repos))
	ctx.Step(`^a run with no repository attribution$`, w.given(repos))
	ctx.Step(`^runs with and without their own start time and a task whose attempt has one$`, w.given(start))
	ctx.Step(`^a run whose captures include completed and still-running steps$`, w.given(step))

	ctx.Step(`^the helper tests for attempt numbering run$`, w.runTests(attempt))
	ctx.Step(`^the helper tests for display titles run$`, w.runTests(title))
	ctx.Step(`^the helper tests for start time selection run$`, w.runTests(start))
	ctx.Step(`^the helper tests for the current step start run$`, w.runTests(step))
	// Repository attribution spans two helpers: run the tests of both.
	ctx.Step(`^the helper tests for repository attribution run$`, func() error {
		if w.top != repos {
			return fmt.Errorf("scenario set up %q, not repository attribution", w.top)
		}
		cmd := exec.Command("go", "test", "-count=1", "-v", "-run", "^("+repos+"|"+lookup+")$", webHelpersPkg)
		cmd.Dir = ".."
		out, err := cmd.CombinedOutput()
		w.output = string(out)
		if err != nil {
			return fmt.Errorf("go test: %w\n%s", err, out)
		}
		return nil
	})

	ctx.Step(`^the run is reported as attempt 2 and the first attempt's run as attempt 1$`,
		w.passed("second attempt is numbered 2"))
	ctx.Step(`^the attempt number is 1, also when the run's attempt is not in the task$`,
		w.passed("run without a task record is attempt 1", "attempt missing from the task is attempt 1"))
	ctx.Step(`^the displayed title is the task's title$`,
		w.passed("task title wins over the run's own task title"))
	ctx.Step(`^the displayed title is the run's stored title, and empty when none is stored$`,
		w.passed("ad-hoc run shows the title stored on the run", "empty when nothing is stored"))
	ctx.Step(`^all the repositories are listed in order, ahead of the single repository field$`,
		w.passed("multi-repo run lists all repositories in order, ahead of the single field"))
	ctx.Step(`^exactly that repository is listed$`,
		w.passed("legacy run with only the single field is attributed to it"))
	ctx.Step(`^no repositories are listed, and looking up an unknown or empty run ID also gives none and is cached$`, func() error {
		if err := w.passed("unattributed run belongs to no repository")(); err != nil {
			return err
		}
		return w.checkLookup(lookup)
	})
	ctx.Step(`^the run's own start time wins, then the attempt's, otherwise the zero time$`,
		w.passed("run's own start wins over the attempt's", "pending run falls back to its attempt's start",
			"zero time without a start or a matching attempt"))
	ctx.Step(`^the latest start of a still-running step is returned, and zero when none is running or captures fail$`,
		w.passed("latest start of a still-running step", "a step that completed after restarting is no longer running",
			"zero when reading captures fails"))
}

func (w *webTaskStackHelpersWorld) checkLookup(name string) error {
	if !strings.Contains(w.output, "--- PASS: "+name+" (") {
		return fmt.Errorf("%s was not reported as passed:\n%s", name, w.output)
	}
	return nil
}
