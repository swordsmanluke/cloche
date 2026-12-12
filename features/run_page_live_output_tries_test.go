package features_test

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/logstream"
)

func init() { registerScenarios(initRunPageLiveOutputTriesScenarios) }

// Step definitions for run_page_live_output_tries.feature. They reuse the
// running-output world: a real store and broadcaster seeded the way the
// daemon fills them, the real handler, and the step detail the page renders.

type liveTriesWorld struct {
	runningOutputWorld
	selectID string   // row to select ("wf/step" for a called workflow's step)
	texts    []string // Output text of each repeated page open
}

func (t *liveTriesWorld) started(runID, step string) {
	t.bc.Publish(runID, logstream.LogLine{Timestamp: time.Now().Format(time.RFC3339), Type: "status",
		Content: "step_started: " + step, StepName: step, RunID: runID})
}

func (t *liveTriesWorld) hostAndCalled(step, hostLine, ownLine string) error {
	if err := t.calledWorkflow("called", step, ""); err != nil {
		return err
	}
	// calledWorkflow streams an empty line for the child; add the real ones.
	t.stream(t.run, step, hostLine)
	t.stream("r-child", step, ownLine)
	t.selectID = "called/" + step
	return nil
}

func (t *liveTriesWorld) retried(step, one, two string) error {
	if _, err := t.begin(domain.RunStateRunning); err != nil {
		return err
	}
	ctx := context.Background()
	at := time.Date(2026, 11, 19, 9, 1, 0, 0, time.UTC)
	if err := t.w.store.SaveCapture(ctx, t.run, &domain.StepExecution{StepName: step, StartedAt: at}); err != nil {
		return err
	}
	if err := t.w.store.SaveCapture(ctx, t.run, &domain.StepExecution{StepName: step, Result: "fail", StartedAt: at, CompletedAt: at.Add(time.Minute)}); err != nil {
		return err
	}
	if err := t.capture(t.run, step, false); err != nil {
		return err
	}
	t.started(t.run, step)
	t.stream(t.run, step, one)
	t.started(t.run, step)
	t.stream(t.run, step, two)
	return nil
}

func (t *liveTriesWorld) selectTry(n int, step string) error {
	if err := t.open(); err != nil {
		return err
	}
	return t.selectStep(fmt.Sprintf("%s-%d", step, n))
}

func (t *liveTriesWorld) notShow(s string) error {
	text, err := t.outputText()
	if err != nil {
		return err
	}
	if strings.Contains(text, s) {
		return fmt.Errorf("step Output shows %q: %s", s, strings.Join(strings.Fields(text), " "))
	}
	return nil
}

func before(text, a, b string) error {
	i, j := strings.Index(text, a), strings.Index(text, b)
	if i < 0 || j < 0 || i > j {
		return fmt.Errorf("want %q before %q in: %s", a, b, strings.Join(strings.Fields(text), " "))
	}
	return nil
}

func initRunPageLiveOutputTriesScenarios(ctx *godog.ScenarioContext) {
	t := &liveTriesWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if t.w != nil {
			t.w.close()
		}
		activeRunPage = nil
		*t = liveTriesWorld{}
		return c, nil
	})

	ctx.Step(`^a running attempt whose step "([^"]*)" printed "([^"]*)" under the host run and "([^"]*)" under the run itself$`, t.hostAndCalled)
	ctx.Step(`^the user opens the live run page 20 times and selects the "([^"]*)" step each time$`, func(string) error {
		for i := 0; i < 20; i++ {
			if err := t.open(); err != nil {
				return err
			}
			if err := t.selectStep(t.selectID); err != nil {
				return err
			}
			text, err := t.outputText()
			if err != nil {
				return err
			}
			t.texts = append(t.texts, text)
		}
		return nil
	})
	ctx.Step(`^every time the step detail Output shows "([^"]*)" before "([^"]*)"$`, func(a, b string) error {
		if len(t.texts) == 0 {
			return fmt.Errorf("no page was opened")
		}
		for i, text := range t.texts {
			if err := before(text, a, b); err != nil {
				return fmt.Errorf("open %d: %w", i+1, err)
			}
		}
		return nil
	})
	ctx.Step(`^a running attempt whose step "([^"]*)" failed on try 1 printing "([^"]*)" and is running try 2 printing "([^"]*)"$`, t.retried)
	ctx.Step(`^the user opens the live run page and selects try (\d+) of the "([^"]*)" step$`, t.selectTry)
	ctx.Step(`^the live step detail Output shows "([^"]*)"$`, t.outputShows)
	ctx.Step(`^the live step detail Output does not show "([^"]*)"$`, t.notShow)
	ctx.Step(`^a running attempt whose step "([^"]*)" is running its only try and printed "([^"]*)" then "([^"]*)"$`, func(step, a, b string) error {
		if err := t.inProgress(step, a); err != nil {
			return err
		}
		t.stream(t.run, step, b)
		return nil
	})
	ctx.Step(`^the user opens the live run page and selects the "([^"]*)" step$`, func(step string) error {
		if err := t.open(); err != nil {
			return err
		}
		return t.selectStep(step)
	})
	ctx.Step(`^the live step detail Output shows "([^"]*)" before "([^"]*)"$`, func(a, b string) error {
		text, err := t.outputText()
		if err != nil {
			return err
		}
		return before(text, a, b)
	})
	var names []string
	ctx.Step(`^a running attempt with steps "([^"]*)", "([^"]*)" and "([^"]*)" each printing their own name$`, func(a, b, c string) error {
		names = []string{a, b, c}
		if _, err := t.begin(domain.RunStateRunning); err != nil {
			return err
		}
		for _, n := range names {
			if err := t.capture(t.run, n, false); err != nil {
				return err
			}
			t.started(t.run, n)
			t.stream(t.run, n, n)
		}
		return nil
	})
	ctx.Step(`^the user opens the live run page$`, t.open)
	ctx.Step(`^selecting each step shows only that step's name in the live step detail Output$`, func() error {
		for _, n := range names {
			if err := t.selectStep(n); err != nil {
				return err
			}
			text, err := t.outputText()
			if err != nil {
				return err
			}
			for _, other := range names {
				if has := strings.Contains(text, other); has != (other == n) {
					return fmt.Errorf("step %q Output: contains %q = %v: %s", n, other, has, strings.Join(strings.Fields(text), " "))
				}
			}
		}
		return nil
	})
}
