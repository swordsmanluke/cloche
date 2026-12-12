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

func init() { registerScenarios(initRunPageLiveTryEvictionScenarios) }

// Step definitions for run_page_live_try_eviction.feature. They seed the real
// store and a real broadcaster, publish enough filler lines after the early
// tries that the broadcaster's capped history evicts them, then open the page
// through the real handler.

type evictionWorld struct{ liveTriesWorld }

// filler publishes n lines of an unrelated step so the history cap evicts the
// oldest lines.
func (e *evictionWorld) filler(n int) {
	for i := 0; i < n; i++ {
		e.stream(e.run, "noise", fmt.Sprintf("noise %d", i))
	}
}

// seedTries seeds a running attempt whose step ran len(outs) tries, the last
// still running. Exactly the first try's two lines (step_started and output)
// are evicted from the broadcaster history.
func (e *evictionWorld) seedTries(step string, outs []string) error {
	if _, err := e.begin(domain.RunStateRunning); err != nil {
		return err
	}
	ctx := context.Background()
	at := time.Date(2026, 11, 19, 9, 1, 0, 0, time.UTC)
	for range outs[:len(outs)-1] {
		if err := e.w.store.SaveCapture(ctx, e.run, &domain.StepExecution{StepName: step, StartedAt: at}); err != nil {
			return err
		}
		if err := e.w.store.SaveCapture(ctx, e.run, &domain.StepExecution{StepName: step, Result: "fail", StartedAt: at, CompletedAt: at.Add(time.Minute)}); err != nil {
			return err
		}
	}
	if err := e.capture(e.run, step, false); err != nil {
		return err
	}
	e.started(e.run, step)
	e.stream(e.run, step, outs[0])
	// The remaining tries add 2 lines each; the filler fills the rest so the
	// history overflows the cap by exactly the first try's 2 lines.
	e.filler(logstream.DefaultHistoryCap - 2*(len(outs)-1))
	for _, out := range outs[1:] {
		e.started(e.run, step)
		e.stream(e.run, step, out)
	}
	if got := len(e.bc.GetHistory(e.run)); got != logstream.DefaultHistoryCap {
		return fmt.Errorf("history has %d lines, want the cap %d", got, logstream.DefaultHistoryCap)
	}
	return nil
}

func initRunPageLiveTryEvictionScenarios(ctx *godog.ScenarioContext) {
	e := &evictionWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if e.w != nil {
			e.w.close()
		}
		activeRunPage = nil
		*e = evictionWorld{}
		return c, nil
	})

	ctx.Step(`^a running attempt whose step "([^"]*)" ran try 1 and is running try 2 printing "([^"]*)", and the live history evicted try 1's lines$`, func(step, two string) error {
		return e.seedTries(step, []string{"try one output", two})
	})
	ctx.Step(`^a running attempt whose step "([^"]*)" ran tries 1 and 2 and is running try 3, and the live history evicted only try 1's lines$`, func(step string) error {
		return e.seedTries(step, []string{"try one output", "try two output", "try three output"})
	})
	ctx.Step(`^the user opens the live run page and selects live try (\d+) of the "([^"]*)" step$`, e.selectTry)
	ctx.Step(`^the user selects live try (\d+) of the "([^"]*)" step$`, func(n int, step string) error {
		return e.selectStep(fmt.Sprintf("%s-%d", step, n))
	})
	ctx.Step(`^the evicted-history Output shows "([^"]*)"$`, e.outputShows)
	ctx.Step(`^the evicted-history Output does not show "([^"]*)"$`, func(s string) error {
		text, err := e.outputText()
		if err != nil {
			return err
		}
		if strings.Contains(text, s) {
			return fmt.Errorf("step Output shows %q: %s", s, strings.Join(strings.Fields(text), " "))
		}
		return nil
	})
}
