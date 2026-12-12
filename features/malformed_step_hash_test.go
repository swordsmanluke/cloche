package features_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initMalformedStepHashScenarios) }

// Steps drive the real Run page in jsdom through the logs-tab harness
// (run_page_logs_tab_test.go): the page's own fetch is answered by the real
// logs API, and the hash is part of the URL the viewer opens.
func initMalformedStepHashScenarios(ctx *godog.ScenarioContext) {
	l := &logsTabWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		l.reset()
		return c, nil
	})

	ctx.Step(`^a finished attempt with logs available for the malformed-hash feature$`, func() error {
		return l.seedSteps(300, "implement", "test")
	})
	ctx.Step(`^the logs API fails for the attempt in the malformed-hash feature$`, func() error {
		if err := l.seedSteps(20, "test"); err != nil {
			return err
		}
		// An unreadable full.log makes the API answer 500.
		p := filepath.Join(l.w.dir, ".cloche", "logs", "ck-42", "att-r-1", "full.log")
		if err := os.Remove(p); err != nil {
			return err
		}
		return os.Mkdir(p, 0o755)
	})
	ctx.Step(`^the viewer opens the run page at "([^"]*)"$`, func(q string) error { return l.open(q) })
	ctx.Step(`^the log well shows log lines$`, func() error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if len(s.Lines) == 0 {
			return fmt.Errorf("the log well shows no lines (state: hidden=%v %q)", s.State.Hidden, s.State.Text)
		}
		return nil
	})
	ctx.Step(`^the logs tab does not show the "([^"]*)" error$`, func(msg string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if !s.State.Hidden || strings.Contains(s.State.Text, msg) {
			return fmt.Errorf("the logs tab shows %q", s.State.Text)
		}
		return nil
	})
	ctx.Step(`^the logs tab shows the "([^"]*)" error$`, func(msg string) error {
		return l.panelText(msg)
	})
	ctx.Step(`^the log well is not scrolled to any step divider$`, func() error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if len(s.Scrolled) != 0 {
			return fmt.Errorf("the log well scrolled to %q", s.Scrolled)
		}
		return nil
	})
	ctx.Step(`^the log well is scrolled to the "([^"]*)" step divider for the malformed-hash feature$`, func(step string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if len(s.Scrolled) == 0 || !strings.HasPrefix(s.Scrolled[len(s.Scrolled)-1], step+" · started") {
			return fmt.Errorf("the log well scrolled to %q, want the %s divider", s.Scrolled, step)
		}
		return nil
	})
}
