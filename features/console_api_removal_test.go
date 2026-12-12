package features_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initConsoleAPIRemovalScenarios) }

// Step definitions for console_api_removal.feature. They run the real handler
// on a real daemon through the shared sweptWorld of console_removal.feature.
func initConsoleAPIRemovalScenarios(ctx *godog.ScenarioContext) {
	w := &sweptWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})
	ctx.Step(`^a trimmed dashboard with a project "([^"]*)" that has tasks with several attempts$`, func(project string) error {
		return trimmedDashboard(w, project)
	})
	ctx.Step(`^these requests are made to the trimmed dashboard:$`, w.request)
	ctx.Step(`^every trimmed dashboard request is answered with the JSON not-found response and no task data$`, func() error {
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
	ctx.Step(`^the operator visits the Status, Tasks, Task, Run and System pages of the trimmed dashboard$`, func() error {
		return w.visitPages("Status", "Tasks", "Task", "Run", "System")
	})
	ctx.Step(`^each trimmed dashboard page shows its tasks, attempts, titles and start times$`, func() error {
		if err := w.pagesShowContent(); err != nil {
			return err
		}
		for _, p := range w.pages {
			if p.name != "Task" {
				continue
			}
			for _, run := range []string{sweptRun, sweptRun + "-retry"} {
				if !strings.Contains(p.view.Text, run) {
					return fmt.Errorf("Task page does not list attempt run %s: %.600s", run, p.view.Text)
				}
			}
			if !regexp.MustCompile(`\d{1,2}:\d{2}`).MatchString(p.view.Text) {
				return fmt.Errorf("Task page shows no start times: %.600s", p.view.Text)
			}
		}
		return nil
	})
	ctx.Step(`^no trimmed dashboard page asks the daemon for anything that is not found$`, w.nothingMissing)
	ctx.Step(`^the tracked document "([^"]*)" mentions neither the task stack nor the task attempts address$`, func(doc string) error {
		files, err := sweptTracked(doc)
		if err != nil {
			return err
		}
		text, ok := files[doc]
		if !ok {
			return fmt.Errorf("%s is not tracked", doc)
		}
		if strings.Contains(text, "tasks/stack") || regexp.MustCompile(`/tasks/\{[^}]*\}/attempts`).MatchString(text) {
			return fmt.Errorf("%s still lists the task stack or task attempts address", doc)
		}
		return nil
	})
	ctx.Step(`^every address listed in that document is served by the trimmed dashboard$`, func() error {
		if w.server == nil {
			if err := trimmedDashboard(w, "cloche"); err != nil {
				return err
			}
		}
		return w.addressesServed("docs/web-dashboard.md")
	})
}

// trimmedDashboard is the swept dashboard plus a second, retried attempt of the
// task, so the Task page has several attempts to list.
func trimmedDashboard(w *sweptWorld, project string) error {
	if err := w.dashboard(project); err != nil {
		return err
	}
	ctx, dir, end := context.Background(), w.d.Dir(project), time.Now()
	if err := w.d.Store.SaveAttempt(ctx, &domain.Attempt{ID: "swept-att-2", TaskID: sweptTask, PreviousAttemptID: "swept-att-1",
		StartedAt: end.Add(-30 * time.Second), Result: domain.AttemptResultSucceeded}); err != nil {
		return err
	}
	run := domain.NewRun(sweptRun+"-retry", "main")
	run.ProjectDir, run.TaskID, run.TaskTitle, run.AttemptID = dir, sweptTask, sweptTaskTitle, "swept-att-2"
	run.IsHost, run.State = true, domain.RunStateSucceeded
	run.StartedAt, run.CompletedAt = end.Add(-30*time.Second), end
	return w.d.Store.CreateRun(ctx, run)
}
