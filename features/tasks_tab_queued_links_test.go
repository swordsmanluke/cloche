package features_test

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
)

func init() { registerScenarios(initTasksTabQueuedLinksScenarios) }

// Layer mapping: the real web handler runs over an in-memory store with a fake
// status-runs provider (the titleLinksWorld of status_task_title_links_test.go).
// Rows are read from the served Tasks tab HTML.

func initTasksTabQueuedLinksScenarios(ctx *godog.ScenarioContext) {
	w := func() *titleLinksWorld { return activeTitleLinks }
	ctx.Step(`^tqlink: project "([^"]*)" has a queued task "([^"]*)" titled "([^"]*)"$`, func(p, id, title string) error {
		return w().queued(p, id, title)
	})
	ctx.Step(`^tqlink: project "([^"]*)" has a queued task "([^"]*)" with no title$`, func(p, id string) error {
		return w().queued(p, id, "")
	})
	ctx.Step(`^tqlink: project "([^"]*)" has a running task "([^"]*)" titled "([^"]*)"$`, func(p, id, title string) error {
		return w().runningTask(p, id, title)
	})
	ctx.Step(`^tqlink: project "([^"]*)" has a running run with no task id titled "([^"]*)"$`, func(p, title string) error {
		x := w()
		if err := x.ensureStore(p); err != nil {
			return err
		}
		x.running.snap.Slots = 3
		x.running.snap.Running = append(x.running.snap.Running, web.StatusRunningRun{RunID: "adhoc-run", TaskTitle: title,
			Project: p, Workflow: "develop", CurrentStep: "implement", Elapsed: time.Minute, Attempt: 1})
		return nil
	})
	ctx.Step(`^tqlink: the user opens the "([^"]*)" Tasks tab$`, func(p string) error {
		x := w()
		x.project = p
		return x.openTasks()
	})
	ctx.Step(`^tqlink: the Queued row titled "([^"]*)" links to "([^"]*)"$`, func(t, href string) error {
		return wantRowLink(w().tasksPage, "status-queued", t, href)
	})
	ctx.Step(`^tqlink: the Queued row id "([^"]*)" links to "([^"]*)"$`, func(id, href string) error {
		return wantRowLink(w().tasksPage, "status-queued", id, href)
	})
	ctx.Step(`^tqlink: no Queued row link goes to "([^"]*)"$`, func(href string) error {
		rows := panelRows(w().tasksPage, "status-queued")
		if len(rows) == 0 {
			return fmt.Errorf("no Queued rows on the page")
		}
		for _, r := range rows {
			for _, a := range rowAnchors(r) {
				if a.href == href {
					return fmt.Errorf("a Queued row links to %s", href)
				}
			}
		}
		return nil
	})
	ctx.Step(`^tqlink: the Running row titled "([^"]*)" links to "([^"]*)"$`, func(t, href string) error {
		return wantRowLink(w().tasksPage, "status-row", t, href)
	})
	ctx.Step(`^tqlink: the Running row titled "([^"]*)" is not a link$`, func(t string) error {
		rows := rowsWithText(w().tasksPage, "status-row", t)
		if len(rows) != 1 {
			return fmt.Errorf("want 1 Running row showing %q, got %d", t, len(rows))
		}
		for _, a := range rowAnchors(rows[0]) {
			if a.text == t {
				return fmt.Errorf("the title %q is a link to %s", t, a.href)
			}
		}
		return nil
	})
	ctx.Step(`^tqlink: the Running row titled "([^"]*)" has no link to a "([^"]*)" page$`, func(t, frag string) error {
		rows := rowsWithText(w().tasksPage, "status-row", t)
		if len(rows) != 1 {
			return fmt.Errorf("want 1 Running row showing %q, got %d", t, len(rows))
		}
		for _, a := range rowAnchors(rows[0]) {
			if strings.Contains(a.href, frag) {
				return fmt.Errorf("the row links to %s", a.href)
			}
		}
		return nil
	})
}

func (w *titleLinksWorld) queued(project, id, title string) error {
	if err := w.ensureStore(project); err != nil {
		return err
	}
	w.running.snap.Slots = 3
	w.running.snap.Queued = append(w.running.snap.Queued, web.StatusQueuedRun{TaskID: id, TaskTitle: title, Project: project,
		ProjectSlug: project, Waiting: 2 * time.Minute})
	return nil
}

type anchor struct{ href, text string }

var (
	rowStartRe = regexp.MustCompile(`<div class="row ([^"]*)">`)
	anchorRe   = regexp.MustCompile(`(?s)<a\b([^>]*)>(.*?)</a>`)
	hrefRe     = regexp.MustCompile(`href="([^"]*)"`)
)

// panelRows returns the HTML of each row of the Running panel carrying class.
func panelRows(page, class string) []string {
	scope := between(page, `class="panel status-running"`, `</section>`)
	idx := rowStartRe.FindAllStringSubmatchIndex(scope, -1)
	var out []string
	for i, m := range idx {
		end := len(scope)
		if i+1 < len(idx) {
			end = idx[i+1][0]
		}
		if scope[m[2]:m[3]] == class {
			out = append(out, scope[m[0]:end])
		}
	}
	return out
}

func rowAnchors(row string) []anchor {
	var out []anchor
	for _, m := range anchorRe.FindAllStringSubmatch(row, -1) {
		a := anchor{text: html.UnescapeString(strings.TrimSpace(tagRe.ReplaceAllString(m[2], "")))}
		if h := hrefRe.FindStringSubmatch(m[1]); h != nil {
			a.href = html.UnescapeString(h[1])
		}
		out = append(out, a)
	}
	return out
}

func rowsWithText(page, class, text string) []string {
	var out []string
	for _, r := range panelRows(page, class) {
		if strings.Contains(html.UnescapeString(r), ">"+text+"<") {
			out = append(out, r)
		}
	}
	return out
}

// wantRowLink wants exactly one link with the given text in the rows of class,
// pointing at href.
func wantRowLink(page, class, text, href string) error {
	var got []string
	for _, r := range panelRows(page, class) {
		for _, a := range rowAnchors(r) {
			if a.text == text {
				got = append(got, a.href)
			}
		}
	}
	if len(got) != 1 || got[0] != href {
		return fmt.Errorf("%s row link %q goes to %v, want [%s]", class, text, got, href)
	}
	return nil
}
