package web

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/project"
)

// The states of the Tasks tab's live area (docs/design/web-redesign.md,
// Project pages > Tasks, States).
const (
	tasksReady   = "ready"   // at least one section has rows
	tasksLoading = "loading" // the data did not arrive within the load budget
	tasksEmpty   = "empty"   // no section has rows
	tasksError   = "error"   // the data could not be loaded
)

// defaultTasksBudget is how long the Tasks tab waits for live data before it
// answers with the loading skeleton, which then reloads itself.
const defaultTasksBudget = 3 * time.Second

// WithTasksLoadBudget sets how long a project's Tasks tab waits for its live
// data before showing the loading skeleton (tests; the default is 3s).
func WithTasksLoadBudget(d time.Duration) HandlerOption {
	return func(h *Handler) { h.tasksBudget = d }
}

// StatusRunsErrProvider is an optional StatusRunsProvider that can fail; the
// Tasks tab then shows "Could not load tasks".
type StatusRunsErrProvider interface {
	StatusRunsErr(ctx context.Context) (StatusSnapshot, error)
}

// repoTab is one entry of the repo sub-tab row.
type repoTab struct {
	Name, Href string
	Current    bool
}

// projectTasks is what the Tasks tab (/{project}) draws: the Status page's
// Needs attention, Running and Recent sections for one project, through the
// same templates (templates/task_sections.html). The field names are the ones
// those templates read from the Status page's data.
type projectTasks struct {
	Scoped      bool // always true: the sections drop their project links
	State       string
	ProjectSlug string
	Repo        string    // the selected repository; empty for All
	RepoTabs    []repoTab // only for projects with more than one repository
	LoopRunning bool
	Attention   []attentionRow
	Heading     string // Running's count: "3 tasks"
	Running     []statusRunRow
	Groups      []statusGroup
	Queued      []statusQueuedRow
	NextHref    string            // the Workflows tab
	SelfHref    string            // this page, for Try again
	Skeleton    []skeletonSection // three rows per section while loading
}

// skeletonSection is one section of the loading state.
type skeletonSection struct {
	Title string
	Rows  []int
}

func skeletonSections() []skeletonSection {
	var out []skeletonSection
	for _, title := range []string{"Needs attention", "Running", "Recent"} {
		out = append(out, skeletonSection{Title: title, Rows: []int{1, 2, 3}})
	}
	return out
}

// live is what the tab's label counts: Needs attention plus Running plus queued.
func (t projectTasks) live() int { return len(t.Attention) + len(t.Running) + len(t.Queued) }

// projectRepoNames lists the [[repositories]] of the project in dir.
func projectRepoNames(dir string) []string {
	if dir == "" {
		return nil
	}
	proj, err := project.Load(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, r := range proj.Repositories {
		names = append(names, r.Name)
	}
	return names
}

// loadProjectTasks gathers the project's live rows, for every repository.
func (h *Handler) loadProjectTasks(ctx context.Context, dir, slug string) (projectTasks, error) {
	var all StatusSnapshot
	if p, ok := h.statusRuns.(StatusRunsErrProvider); ok {
		var err error
		if all, err = p.StatusRunsErr(ctx); err != nil {
			return projectTasks{}, err
		}
	} else {
		all = h.statusSnapshot(ctx)
	}
	view := buildStatusView(filterStatusSnapshot(all, slug))
	h.addRunningLogsLinks(ctx, view.Running)
	t := projectTasks{
		Scoped:      true,
		ProjectSlug: slug,
		Attention:   h.liveAttentionRows(ctx, slug),
		Running:     view.Running,
		Queued:      view.Queued,
		NextHref:    "/" + slug + "/workflows",
		SelfHref:    "/" + slug,
		Skeleton:    skeletonSections(),
		LoopRunning: h.loopStatusFn != nil && h.loopStatusFn(dir),
	}
	return t, nil
}

// forRepo narrows the rows to those attributed to repo ("" keeps all) and
// settles the Running heading and the section state. Whether anything has
// finished is asked of the store, since Recent is drawn by the browser.
func (h *Handler) forRepo(ctx context.Context, t projectTasks, dir, repo string) projectTasks {
	t.Repo = repo
	if repo != "" {
		t.Attention = slices.DeleteFunc(slices.Clone(t.Attention), func(r attentionRow) bool { return !slices.Contains(r.Repos, repo) })
		t.Running = slices.DeleteFunc(slices.Clone(t.Running), func(r statusRunRow) bool { return !slices.Contains(r.Repos, repo) })
		t.Queued = slices.DeleteFunc(slices.Clone(t.Queued), func(r statusQueuedRow) bool { return !slices.Contains(r.Repos, repo) })
	}
	t.Groups = groupRunning(t.Running, "")
	noun := "tasks"
	if n := len(t.Running) + len(t.Queued); n == 1 {
		noun = "task"
	}
	t.Heading = fmt.Sprintf("%d %s", len(t.Running)+len(t.Queued), noun)
	t.State = tasksReady
	if t.live() == 0 {
		hasFinished := false
		if fs, ok := h.store.(ports.FinishedRunStore); ok {
			runs, err := listFinishedRuns(ctx, fs, ports.FinishedRunQuery{ProjectDir: dir, Limit: 1}, repo)
			if err != nil {
				t.State = tasksError // not knowing whether anything finished, the tab cannot say it is empty
				return t
			}
			hasFinished = len(runs) > 0
		}
		if !hasFinished {
			t.State = tasksEmpty
		}
	}
	return t
}

// projectTasksFor builds the Tasks tab of the project in dir, and the count
// its label shows (always the whole project's, whatever repository is open).
// A load that outlasts the budget gives the loading state, one that fails the
// error state.
func (h *Handler) projectTasksFor(ctx context.Context, dir, slug, repo string) (projectTasks, int) {
	type result struct {
		t   projectTasks
		err error
	}
	done := make(chan result, 1)
	go func() {
		t, err := h.loadProjectTasks(ctx, dir, slug)
		done <- result{t, err}
	}()
	budget := h.tasksBudget
	if budget <= 0 {
		budget = defaultTasksBudget
	}
	timer := time.NewTimer(budget)
	defer timer.Stop()

	base := projectTasks{Scoped: true, ProjectSlug: slug, Repo: repo, NextHref: "/" + slug + "/workflows",
		SelfHref: "/" + slug, Skeleton: skeletonSections()}
	if repo != "" {
		base.SelfHref += "/" + url.PathEscape(repo)
	}
	select {
	case res := <-done:
		if res.err != nil {
			base.State = tasksError
			return base, 0
		}
		count := res.t.live()
		t := h.forRepo(ctx, res.t, dir, repo)
		t.SelfHref = base.SelfHref
		return t, count
	case <-timer.C:
		base.State = tasksLoading
	case <-ctx.Done():
		base.State = tasksLoading
	}
	return base, 0
}

// repoTabs is the sub-tab row: All plus one tab per repository, only for a
// project with more than one.
func repoTabs(dir, slug, current string) []repoTab {
	names := projectRepoNames(dir)
	if len(names) < 2 {
		return nil
	}
	tabs := []repoTab{{Name: "All", Href: "/" + slug, Current: current == ""}}
	for _, n := range names {
		tabs = append(tabs, repoTab{Name: n, Href: "/" + slug + "/" + url.PathEscape(n), Current: n == current})
	}
	return tabs
}
