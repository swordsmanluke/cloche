package features_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initConsoleRunAPIRemovalScenarios) }

// Step definitions for console_run_api_removal.feature. They run the real
// handler on a real daemon through the shared sweptWorld of
// console_removal.feature.
func initConsoleRunAPIRemovalScenarios(ctx *godog.ScenarioContext) {
	w := &sweptWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})
	ctx.Step(`^a pruned dashboard with a project "([^"]*)" that has a finished run with a branch and a diff$`, func(project string) error {
		if err := w.dashboard(project); err != nil {
			return err
		}
		// What the removed endpoints used to read: a result branch in the run's KV store.
		return w.d.Store.SetContextKey(context.Background(), sweptTask, "swept-att-1", sweptRun, "child_branch", "cloche/swept-branch")
	})
	ctx.Step(`^these requests are made to the pruned dashboard:$`, func(t *godog.Table) error {
		// The table names run-1; the seeded run has its own ID.
		for _, row := range t.Rows[1:] {
			row.Cells[1].Value = strings.ReplaceAll(row.Cells[1].Value, "run-1", sweptRun)
		}
		return w.request(t)
	})
	ctx.Step(`^every pruned dashboard request is answered with the JSON not-found response and no run data$`, func() error {
		if err := w.allRefused(); err != nil {
			return err
		}
		for _, a := range w.answers {
			if a.status != 404 || !strings.Contains(a.body, `"error"`) {
				return fmt.Errorf("%s: want the JSON 404, got %d %.200s", a.request, a.status, a.body)
			}
		}
		return nil
	})
}
