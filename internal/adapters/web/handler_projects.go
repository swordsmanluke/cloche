package web

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"time"
)

// projectsPeriod is the window the Projects page's counts cover. The column
// headings (projectsPeriodLabel) and the query's since come from it, so they
// cannot drift apart.
const projectsPeriod = 24 * time.Hour

const projectsPeriodLabel = "last 24h"

// ProjectCounts is what the Projects page reads: aggregate queries only, so it
// never loads the runs themselves.
type ProjectCounts interface {
	CountFinishedSince(ctx context.Context, sinceMs int64, projectDir string) (finished, failed int, err error)
	CountActiveRunsByProject(ctx context.Context, projectDir string, hostOnly bool) (int, error)
	CountWaitingRunsByProject(ctx context.Context, projectDir string, hostOnly bool) (int, error)
	CountTasksCompletedSince(ctx context.Context, sinceMs int64) (map[string]int, error)
	CountSucceededSince(ctx context.Context, sinceMs int64) (map[string]int, error)
}

// WithProjectCounts sets where the Projects page reads its counts; the default
// is the run store.
func WithProjectCounts(c ProjectCounts) HandlerOption {
	return func(h *Handler) { h.projectCounts = c }
}

// projectCountsFor is the counts source: the injected one, else the run store
// when it can answer every query, else a source of zeros.
func (h *Handler) projectCountsFor() ProjectCounts {
	if h.projectCounts != nil {
		return h.projectCounts
	}
	if c, ok := h.store.(ProjectCounts); ok {
		return c
	}
	return noProjectCounts{}
}

type noProjectCounts struct{}

func (noProjectCounts) CountFinishedSince(context.Context, int64, string) (int, int, error) {
	return 0, 0, nil
}
func (noProjectCounts) CountActiveRunsByProject(context.Context, string, bool) (int, error) {
	return 0, nil
}
func (noProjectCounts) CountWaitingRunsByProject(context.Context, string, bool) (int, error) {
	return 0, nil
}
func (noProjectCounts) CountTasksCompletedSince(context.Context, int64) (map[string]int, error) {
	return nil, nil
}
func (noProjectCounts) CountSucceededSince(context.Context, int64) (map[string]int, error) {
	return nil, nil
}

var _ ProjectCounts = noProjectCounts{}

// projectCountsOf is one project's raw numbers.
type projectCountsOf struct {
	Failed          int
	Succeeded       int
	TasksCompleted  int
	Active, Waiting int
}

// projectRow is one row of the Projects table.
type projectRow struct {
	Slug      string
	Name      string
	Running   bool // the loop is running
	Tasks     int  // tasks completed in the period
	Succeeded int  // runs that succeeded (not cancelled), in the period
	Failed    int
	Now       string // "2 running, 1 queued" or "idle"
}

// projectNow is the "Now" cell.
func projectNow(active, waiting int) string {
	switch {
	case active > 0 && waiting > 0:
		return fmt.Sprintf("%d running, %d queued", active, waiting)
	case active > 0:
		return fmt.Sprintf("%d running", active)
	case waiting > 0:
		return fmt.Sprintf("%d queued", waiting)
	}
	return "idle"
}

// buildProjectRows turns the daemon's projects and their counts into rows,
// ordered by name. A project without counts gets zeros.
func buildProjectRows(dirs []string, loopRunning func(string) bool, counts map[string]projectCountsOf) []projectRow {
	slugs := projectSlugs(dirs)
	rows := make([]projectRow, 0, len(dirs))
	for _, dir := range dirs {
		c := counts[dir]
		rows = append(rows, projectRow{
			Slug: slugs[dir], Name: slugs[dir],
			Running:   loopRunning != nil && loopRunning(dir),
			Tasks:     c.TasksCompleted,
			Succeeded: c.Succeeded,
			Failed:    c.Failed,
			Now:       projectNow(c.Active, c.Waiting),
		})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows
}

// projectsPageData reads everything the Projects page and its live fragment show.
func (h *Handler) projectsPageData(ctx context.Context) (map[string]any, int) {
	data := map[string]any{"Title": "Projects", "Period": projectsPeriodLabel}
	rows, err := h.projectRows(ctx)
	status := http.StatusOK
	if err != nil {
		log.Printf("web: projects page: %v", err)
		data["LoadError"] = err.Error()
		status = http.StatusInternalServerError
	}
	data["Rows"] = rows
	return data, status
}

func (h *Handler) projectRows(ctx context.Context) ([]projectRow, error) {
	dirs, err := h.store.ListProjects(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing projects: %w", err)
	}
	src := h.projectCountsFor()
	sinceMs := h.trendsNow().Add(-projectsPeriod).UnixMilli()
	tasks, err := src.CountTasksCompletedSince(ctx, sinceMs)
	if err != nil {
		return nil, fmt.Errorf("counting completed tasks: %w", err)
	}
	succeeded, err := src.CountSucceededSince(ctx, sinceMs)
	if err != nil {
		return nil, fmt.Errorf("counting succeeded runs: %w", err)
	}
	counts := make(map[string]projectCountsOf, len(dirs))
	for _, dir := range dirs {
		c := projectCountsOf{TasksCompleted: tasks[dir], Succeeded: succeeded[dir]}
		if _, c.Failed, err = src.CountFinishedSince(ctx, sinceMs, dir); err != nil {
			return nil, fmt.Errorf("counting finished runs of %s: %w", dir, err)
		}
		if c.Active, err = src.CountActiveRunsByProject(ctx, dir, false); err != nil {
			return nil, fmt.Errorf("counting active runs of %s: %w", dir, err)
		}
		if c.Waiting, err = src.CountWaitingRunsByProject(ctx, dir, false); err != nil {
			return nil, fmt.Errorf("counting waiting runs of %s: %w", dir, err)
		}
		counts[dir] = c
	}
	return buildProjectRows(dirs, h.loopStatusFn, counts), nil
}

// handleProjects renders the Projects page.
func (h *Handler) handleProjects(w http.ResponseWriter, r *http.Request) {
	data, status := h.projectsPageData(r.Context())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := h.page(r, "projects").ExecuteTemplate(w, "layout", data); err != nil {
		log.Printf("web: projects page: %v", err)
	}
}

// handleProjectsRows serves just the table body, for the page's live update.
func (h *Handler) handleProjectsRows(w http.ResponseWriter, r *http.Request) {
	data, status := h.projectsPageData(r.Context())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := h.pages["projects"].ExecuteTemplate(w, "projects_rows", data); err != nil {
		log.Printf("web: projects rows: %v", err)
	}
}
