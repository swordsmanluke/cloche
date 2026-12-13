package features_test

import (
	"context"
	"fmt"
	"strconv"

	"github.com/cucumber/godog"
)

// Step definitions for features/failure_summary_child_run.feature. They reuse
// the land-cause world's store builder and real-binary runner (lcBuild,
// lcRunSummary): failed attempts in a real store, the real cloche binary
// against a real gRPC server.

func init() { registerScenarios(initFailureSummaryChildRunScenarios) }

func initFailureSummaryChildRunScenarios(ctx *godog.ScenarioContext) {
	w := &lcWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = lcWorld{}
		return c, nil
	})
	setChild := func(step, out string) {
		for i := range w.attempts {
			w.attempts[i].childStep, w.attempts[i].childOut = step, out
		}
	}

	ctx.Step(`^a task whose failed attempts each have a host run and a child run where "([^"]*)" failed$`, func(step string) error {
		w.attempts = []lcAttempt{{hasChild: true, childStep: step}, {hasChild: true, childStep: step}}
		return nil
	})
	ctx.Step(`^the child run's "([^"]*)" step output ends in "([^"]*)"$`, func(step, last string) error {
		out, lines := lcOutput(3, last)
		w.lines = lines
		setChild(step, out)
		return nil
	})
	ctx.Step(`^the host run has its own output for a different step, ending in "([^"]*)"$`, func(last string) error {
		for i := range w.attempts {
			w.attempts[i].step, w.attempts[i].output = "prepare", "host log\n"+last+"\n"
		}
		return nil
	})
	ctx.Step(`^the child run's "([^"]*)" step output has (\d+) lines ending in "([^"]*)"$`, func(step, n, last string) error {
		count, err := strconv.Atoi(n)
		if err != nil {
			return err
		}
		out, lines := lcOutput(count, last)
		w.lines = lines
		setChild(step, out)
		return nil
	})
	ctx.Step(`^the child run's "([^"]*)" step has no captured output$`, func(step string) error {
		setChild(step, "")
		return nil
	})
	ctx.Step(`^a task whose latest attempt failed in its host run at step "([^"]*)" with output ending in "([^"]*)"$`, func(step, last string) error {
		out, lines := lcOutput(3, last)
		w.lines = lines
		w.attempts = []lcAttempt{{step: step, output: out}}
		return nil
	})
	ctx.Step(`^the user runs "([^"]*)" for the child-run task$`, func(line string) error {
		if line != "cloche failure-summary" {
			return fmt.Errorf("unsupported command %q", line)
		}
		w.summary, w.cmdErr = lcRunSummary(w.attempts)
		return nil
	})
	ctx.Step(`^the child-run failure-summary command succeeds$`, func() error {
		if w.cmdErr != nil {
			return fmt.Errorf("command failed: %v\n%s", w.cmdErr, w.summary)
		}
		return nil
	})
	ctx.Step(`^the child-run summary names the failing step "([^"]*)"$`, func(step string) error {
		return lcHas(w.summary, fmt.Sprintf("failed at step %q", step), true)
	})
	ctx.Step(`^the child-run summary does not name the step "([^"]*)"$`, func(step string) error {
		return lcHas(w.summary, fmt.Sprintf("failed at step %q", step), false)
	})
	ctx.Step(`^the child-run summary contains "([^"]*)"$`, func(want string) error {
		return lcHas(w.summary, want, true)
	})
	ctx.Step(`^the child-run summary does not contain "([^"]*)"$`, func(want string) error {
		return lcHas(w.summary, want, false)
	})
	ctx.Step(`^the child-run summary contains the 20th line from the end of the child output$`, func() error {
		return lcHas(w.summary, w.fromEnd(20), true)
	})
	ctx.Step(`^the child-run summary does not contain the 21st line from the end of the child output$`, func() error {
		return lcHas(w.summary, w.fromEnd(21), false)
	})
	ctx.Step(`^the child-run summary says that no step output was captured$`, func() error {
		return lcHas(w.summary, "No step output was captured", true)
	})
}
