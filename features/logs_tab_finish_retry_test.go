package features_test

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initLogsTabFinishRetryScenarios) }

// Step definitions for logs_tab_finish_retry.feature. They reuse the follow
// tail driver (real page scripts in jsdom against the real handler); the run
// record's state in the store decides what each refetch of the run page shows,
// and the driver can make run page fetches fail.

func initLogsTabFinishRetryScenarios(ctx *godog.ScenarioContext) {
	f := &followWorld{}
	var counted int
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		f.stop()
		counted = 0
		return c, nil
	})
	const sfx = ` for the finish retry feature$`

	pageFetches := func() int {
		n := 0
		for _, r := range f.snap.Reqs {
			if !strings.HasPrefix(r, "/api/") {
				n++
			}
		}
		return n
	}
	openRunning := func() error {
		if err := f.seed(0, 30, "test"); err != nil {
			return err
		}
		return f.open()
	}
	fail := func(where, at string) error {
		c := context.Background()
		step := strings.TrimSpace(where[strings.LastIndex(where, ">")+1:])
		t, err := time.Parse("2006-01-02 15:04:05", logsTabStart.Format("2006-01-02")+" "+at)
		if err != nil {
			return err
		}
		st := f.l.w.store
		r, err := st.GetRun(c, f.run.ID)
		if err != nil {
			return err
		}
		r.State, r.CompletedAt = domain.RunStateFailed, t
		if err := st.UpdateRun(c, r); err != nil {
			return err
		}
		return st.SaveCapture(c, r.ID, &domain.StepExecution{StepName: step, Result: "fail", StartedAt: logsTabStart, CompletedAt: t})
	}

	ctx.Step(`^a running attempt in follow mode whose run page still reads running after the stream is done`+sfx, openRunning)
	ctx.Step(`^the stream reports done and the run becomes failed at "([^"]*)" at (\d\d:\d\d:\d\d)`+sfx, func(where, at string) error {
		// The stream is done while the run record still says running; the
		// first refetch sees that, and the run turns terminal afterwards.
		if err := f.send(map[string]any{"done": true, "wait": 100}); err != nil {
			return err
		}
		if err := fail(where, at); err != nil {
			return err
		}
		return f.send(map[string]any{"wait": 1200})
	})
	ctx.Step(`^the run page was fetched more than once`+sfx, func() error {
		if n := pageFetches(); n < 2 {
			return fmt.Errorf("the run page was fetched %d time(s), want more than one: %v", n, f.snap.Reqs)
		}
		return nil
	})
	ctx.Step(`^the closing row of the retried well reads "([^"]*)"`+sfx, func(text string) error {
		c := f.snap.Children
		last := ""
		if len(c) > 0 {
			last = c[len(c)-1].Text
		}
		if last != text {
			return fmt.Errorf("the last row reads %q, want %q", last, text)
		}
		return nil
	})
	ctx.Step(`^the page header no longer offers Stop after the retry`+sfx, func() error {
		for _, a := range f.snap.Actions {
			if a == "Stop" {
				return fmt.Errorf("the header still has Stop: %v", f.snap.Actions)
			}
		}
		return nil
	})

	ctx.Step(`^a running attempt in follow mode whose first run page fetch fails`+sfx, func() error {
		if err := openRunning(); err != nil {
			return err
		}
		return f.send(map[string]any{"failPage": 1})
	})
	ctx.Step(`^the stream reports done and the run is already failed at "([^"]*)" at (\d\d:\d\d:\d\d)`+sfx, func(where, at string) error {
		if err := fail(where, at); err != nil {
			return err
		}
		return f.send(map[string]any{"done": true, "wait": 1200})
	})

	ctx.Step(`^a running attempt in follow mode whose run page always reads running`+sfx, openRunning)
	ctx.Step(`^the stream reports done and the viewer waits for the retries to finish`+sfx, func() error {
		return f.send(map[string]any{"done": true, "wait": 4000})
	})
	ctx.Step(`^the run page was fetched a bounded number of times, more than once and at most 10,`+sfx, func() error {
		n := pageFetches()
		if n < 2 || n > 10 {
			return fmt.Errorf("the run page was fetched %d times, want 2 to 10", n)
		}
		counted = n
		return nil
	})
	ctx.Step(`^the page makes no further run page fetches`+sfx, func() error {
		if err := f.send(map[string]any{"wait": 1500}); err != nil {
			return err
		}
		if n := pageFetches(); n != counted {
			return fmt.Errorf("the run page was fetched %d times, was %d before waiting", n, counted)
		}
		return nil
	})

	ctx.Step(`^a running attempt in follow mode whose run page reads failed at "([^"]*)" at (\d\d:\d\d:\d\d)`+sfx, func(where, at string) error {
		if err := openRunning(); err != nil {
			return err
		}
		return fail(where, at)
	})
	ctx.Step(`^the stream reports done`+sfx, func() error {
		return f.send(map[string]any{"done": true, "wait": 1200})
	})
	ctx.Step(`^the run page was fetched exactly once`+sfx, func() error {
		if n := pageFetches(); n != 1 {
			return fmt.Errorf("the run page was fetched %d times, want exactly one: %v", n, f.snap.Reqs)
		}
		return nil
	})
}
