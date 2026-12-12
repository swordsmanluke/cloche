package features_test

import (
	"context"
	"fmt"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initScopedRecentTasklessLinksScenarios) }

// Steps for scoped_recent_taskless_links.feature. The real handler serves
// /api/recent-runs over a seeded sqlite store and the real status-recent.js
// renders it in jsdom (via the status_recent_runs driver).
// tasklessLinksWorld is shared with taskless_run_link_destination_test.go,
// which reuses this file's "has a recent run ... for task" step.
var tasklessLinksWorld = &statusRecentWorld{}

func initScopedRecentTasklessLinksScenarios(ctx *godog.ScenarioContext) {
	w := tasklessLinksWorld
	rowIDs := map[string]string{} // run name -> data-id of its row (task ID, or the run ID)
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = statusRecentWorld{}
		rowIDs = map[string]string{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})
	open := func() error {
		if w.server == nil {
			return w.openStatus()
		}
		return nil
	}

	ctx.Step(`^the project "([^"]*)" has a recent run "([^"]*)" for task "([^"]*)"$`, func(proj, run, task string) error {
		if err := open(); err != nil {
			return err
		}
		rowIDs[run] = task
		r := mkRun(task, "Task "+task, "passed", "", 1, w.at("11:00"))
		r.Project, r.RunID = proj, run
		return w.seedAll([]srRun{r})
	})
	ctx.Step(`^the project "([^"]*)" has a recent run "([^"]*)" with no task$`, func(proj, run string) error {
		if err := open(); err != nil {
			return err
		}
		rowIDs[run] = run
		r := domain.NewRun(run, "develop")
		r.ProjectDir = "/work/" + proj
		r.State = domain.RunStateSucceeded
		r.Title = "Task-less " + run
		r.CompletedAt = w.at("10:00")
		r.StartedAt = r.CompletedAt.Add(-10 * 60 * 1e9)
		return w.store.CreateRun(context.Background(), r)
	})
	ctx.Step(`^I open the "/([^"]*)" page$`, func(slug string) error {
		w.req.Project = slug
		w.req.NowMs = w.at("12:00").UnixMilli()
		return w.drive()
	})
	ctx.Step(`^I open the global status page$`, func() error {
		w.req.Project = ""
		w.req.NowMs = w.at("12:00").UnixMilli()
		return w.drive()
	})
	hrefs := func() []string {
		var out []string
		for _, r := range w.runRows() {
			out = append(out, r.Href)
		}
		return out
	}
	rowFor := func(id string) *srRow {
		for _, r := range w.runRows() {
			if r.ID == id {
				return &r
			}
		}
		return nil
	}
	ctx.Step(`^the Recent row for that run links to "([^"]*)"$`, func(href string) error {
		rows := w.runRows()
		if len(rows) != 1 || rows[0].Href != href {
			return fmt.Errorf("row hrefs %v, want [%s]", hrefs(), href)
		}
		return nil
	})
	ctx.Step(`^the Recent row for "([^"]*)" links to "([^"]*)"$`, func(run, href string) error {
		if r := rowFor(rowIDs[run]); r != nil && r.Href == href {
			return nil
		}
		return fmt.Errorf("no row for %q links to %s; hrefs %v", run, href, hrefs())
	})
	ctx.Step(`^the Recent row for that run does not link to "([^"]*)"$`, func(href string) error {
		for _, h := range hrefs() {
			if h == href {
				return fmt.Errorf("a row links to %s", href)
			}
		}
		return nil
	})
}
