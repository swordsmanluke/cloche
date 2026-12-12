package features_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initTasklessRunLinkDestinationScenarios) }

// Steps for taskless_run_link_destination.feature. The real handler serves a
// seeded sqlite store; the real status-recent.js renders the project's Recent
// list in jsdom, and the link it produces is then followed over HTTP.
func initTasklessRunLinkDestinationScenarios(ctx *godog.ScenarioContext) {
	w := tasklessLinksWorld
	var (
		chain  []string // every path visited, in order, ending at the final page
		status int
		body   string
	)
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = statusRecentWorld{}
		chain, status, body = nil, 0, ""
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
	seedTaskless := func(proj, run, title string, state domain.RunState) error {
		if err := open(); err != nil {
			return err
		}
		r := domain.NewRun(run, "develop")
		r.ProjectDir = "/work/" + proj
		r.State = state
		r.Title = title
		r.CompletedAt = w.at("10:00")
		r.StartedAt = r.CompletedAt.Add(-10 * 60 * 1e9)
		return w.store.CreateRun(context.Background(), r)
	}
	// get follows redirects, recording each path.
	get := func(path string) error {
		if err := open(); err != nil {
			return err
		}
		client := &http.Client{CheckRedirect: func(req *http.Request, _ []*http.Request) error {
			chain = append(chain, req.URL.Path)
			return nil
		}}
		chain = []string{strings.SplitN(path, "?", 2)[0]}
		resp, err := client.Get(w.server.URL + path)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		status, body = resp.StatusCode, string(b)
		return err
	}
	final := func() string { return chain[len(chain)-1] }

	ctx.Step(`^the project "([^"]*)" has a task-less run "([^"]*)" titled "([^"]*)"$`, func(proj, run, title string) error {
		return seedTaskless(proj, run, title, domain.RunStateSucceeded)
	})
	ctx.Step(`^the project "([^"]*)" has a failed task-less run "([^"]*)"$`, func(proj, run string) error {
		return seedTaskless(proj, run, "Failing "+run, domain.RunStateFailed)
	})
	ctx.Step(`^I follow the Recent link for "([^"]*)" on the "([^"]*)" page$`, func(run, page string) error {
		w.req.Project = strings.TrimPrefix(page, "/")
		w.req.NowMs = w.at("12:00").UnixMilli()
		if err := w.drive(); err != nil {
			return err
		}
		for _, r := range w.runRows() {
			if r.ID == run {
				return get(r.Href)
			}
		}
		return fmt.Errorf("no Recent row for %q", run)
	})
	ctx.Step(`^I open "([^"]*)" directly$`, get)
	ctx.Step(`^I end up on a page that shows run "([^"]*)"$`, func(run string) error {
		if status != http.StatusOK {
			return fmt.Errorf("final page %s has status %d", final(), status)
		}
		if !strings.Contains(body, run) {
			return fmt.Errorf("page %s does not mention run %q", final(), run)
		}
		return nil
	})
	ctx.Step(`^the page shows the title "([^"]*)"$`, func(title string) error {
		if !strings.Contains(body, "<h1>"+title+"</h1>") {
			return fmt.Errorf("page %s has no h1 %q", final(), title)
		}
		return nil
	})
	ctx.Step(`^I am not on the project's Tasks page$`, func() error {
		if p := final(); p == "/alpha" || p == "/alpha/" {
			return fmt.Errorf("ended on the Tasks page %s (chain %v)", p, chain)
		}
		return nil
	})
	ctx.Step(`^the page shows run "([^"]*)" as failed$`, func(run string) error {
		if !strings.Contains(body, run) || !strings.Contains(body, ">Failed<") {
			return fmt.Errorf("page %s does not show %q as failed", final(), run)
		}
		return nil
	})
	ctx.Step(`^I end up on "([^"]*)"$`, func(path string) error {
		task := path[strings.LastIndex(path, "/")+1:]
		alt := path[:strings.LastIndex(path, "/")] + "/tasks/" + url.PathEscape(task)
		if p := final(); p != path && p != alt {
			return fmt.Errorf("ended on %s, want %s (chain %v)", p, path, chain)
		}
		return nil
	})
	ctx.Step(`^the response is "not found"$`, func() error {
		if status != http.StatusNotFound {
			return fmt.Errorf("status %d, want 404", status)
		}
		return nil
	})
}
