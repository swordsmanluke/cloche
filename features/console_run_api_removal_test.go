package features_test

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/activitylog"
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
	ctx.Step(`^a pruned dashboard with a project "([^"]*)" that has recent activity$`, func(project string) error {
		if err := w.dashboard(project); err != nil {
			return err
		}
		return w.d.Store.AppendActivityEntry(context.Background(), w.d.Dir(project), activitylog.Entry{
			Timestamp: time.Now(), Kind: activitylog.EventKind("run_started"), WorkflowName: "main"})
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
	ctx.Step(`^the operator visits the Status, Tasks, Task, Run and System pages of the pruned dashboard$`, func() error {
		return w.visitPages("Status", "Tasks", "Task", "Run", "System")
	})
	ctx.Step(`^each pruned dashboard page shows its own content with no script errors$`, w.pagesShowContent)
	ctx.Step(`^no pruned dashboard page asks the daemon for anything that is not found$`, w.nothingMissing)
	ctx.Step(`^the operator requests the remaining run and project APIs of the pruned dashboard$`, func() error {
		for _, path := range []string{
			"/api/projects",
			"/api/runs/" + sweptRun,
			"/api/projects/" + w.project + "/tasks",
			"/api/recent-runs",
		} {
			status, body, _, err := w.send("GET", path, "", "")
			if err != nil {
				return err
			}
			w.answers = append(w.answers, sweptAnswer{"GET " + path, status, body})
		}
		return nil
	})
	ctx.Step(`^each remaining pruned dashboard API answers successfully with its data$`, func() error {
		if len(w.answers) == 0 {
			return fmt.Errorf("no request was made")
		}
		for _, a := range w.answers {
			if a.status != 200 || strings.TrimSpace(a.body) == "" {
				return fmt.Errorf("%s: want 200 with data, got %d %.200s", a.request, a.status, a.body)
			}
		}
		return nil
	})
	ctx.Step(`^the tracked document "([^"]*)" mentions none of the run branch, diff, console or activity addresses$`, func(doc string) error {
		files, err := sweptTracked(doc)
		if err != nil {
			return err
		}
		text, ok := files[doc]
		if !ok {
			return fmt.Errorf("%s is not tracked", doc)
		}
		for _, gone := range []string{"/branch", "/diff", "/console", "/api/activity"} {
			if strings.Contains(text, "/api/runs/{id}"+gone) || (gone == "/api/activity" && strings.Contains(text, gone)) {
				return fmt.Errorf("%s still lists %s", doc, gone)
			}
		}
		return nil
	})
	ctx.Step(`^every address listed in that document is served by the pruned dashboard$`, func() error {
		if w.server == nil {
			if err := w.dashboard("cloche"); err != nil {
				return err
			}
		}
		return w.addressesServed("docs/web-dashboard.md")
	})
}
