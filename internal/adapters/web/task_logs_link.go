package web

import (
	"context"
	"log"
	"net/url"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// runLogsURL is the Logs link of a task: the Logs tab of the Run page of
// the task's attempt runID.
func runLogsURL(slug, taskID, runID string) string {
	return "/" + url.PathEscape(slug) + "/tasks/" + url.PathEscape(taskID) + "/runs/" + url.PathEscape(runID) + "?tab=logs"
}

// latestAttemptRun is the newest top-level run (attempt) among a task's
// runs, or nil when it has none. Child runs belong to their attempt.
func latestAttemptRun(runs []*domain.Run) *domain.Run {
	ids := map[string]bool{}
	for _, r := range runs {
		ids[r.ID] = true
	}
	var latest *domain.Run
	for _, r := range runs {
		if r.ParentRunID != "" && ids[r.ParentRunID] {
			continue
		}
		if latest == nil || !r.StartedAt.Before(latest.StartedAt) {
			latest = r
		}
	}
	return latest
}

// logsLinker finds the Logs link of tasks, asking the store once per task.
type logsLinker struct {
	h     *Handler
	ctx   context.Context
	dirs  map[string]string // project slug -> project dir
	cache map[string]string
}

func (h *Handler) newLogsLinker(ctx context.Context) *logsLinker {
	l := &logsLinker{h: h, ctx: ctx, dirs: map[string]string{}, cache: map[string]string{}}
	dirs, err := h.store.ListProjects(ctx)
	if err != nil {
		log.Printf("web: logs links: list projects: %v", err) // rows lose their Logs links
	}
	for dir, slug := range projectSlugs(dirs) {
		l.dirs[slug] = dir
	}
	return l
}

// href is the Logs link of task taskID in the project with the given slug;
// empty when the task has no attempt.
func (l *logsLinker) href(slug, taskID string) string {
	dir, ok := l.dirs[slug]
	if !ok || taskID == "" {
		return ""
	}
	key := slug + "\x00" + taskID
	if v, ok := l.cache[key]; ok {
		return v
	}
	href := ""
	runs, err := l.h.store.ListRunsFiltered(l.ctx, domain.RunListFilter{ProjectDir: dir, TaskID: taskID})
	if err != nil {
		log.Printf("web: logs link for task %s: %v", taskID, err) // the row shows no Logs link
	} else if r := latestAttemptRun(runs); r != nil {
		href = runLogsURL(slug, taskID, r.ID)
	}
	l.cache[key] = href
	return href
}

// addRunningLogsLinks sets LogsHref on each Running row.
func (h *Handler) addRunningLogsLinks(ctx context.Context, rows []statusRunRow) {
	if len(rows) == 0 {
		return
	}
	l := h.newLogsLinker(ctx)
	for i := range rows {
		rows[i].LogsHref = l.href(rows[i].Project, rows[i].ID)
	}
}
