package web

import (
	"context"
	"fmt"
)

// projectTasks is what the Tasks tab (/{project}) draws: the Status page's
// Needs attention, Running and Recent sections for one project, through the
// same templates (templates/task_sections.html). The field names are the ones
// those templates read from the Status page's data.
type projectTasks struct {
	Scoped      bool // always true: the sections drop their project links
	ProjectSlug string
	Attention   []attentionRow
	Heading     string // Running's count: "3 tasks"
	Running     []statusRunRow
	Groups      []statusGroup
	Queued      []statusQueuedRow
	NextHref    string
}

// projectTasks builds the Tasks tab for the project with this slug. The
// System pseudo-project has no Tasks tab, and its rows (project-less
// attention items) never match a real slug.
func (h *Handler) projectTasks(ctx context.Context, slug string) projectTasks {
	snap := filterStatusSnapshot(h.statusSnapshot(ctx), slug)
	view := buildStatusView(snap)
	live := len(view.Running) + len(view.Queued)
	noun := "tasks"
	if live == 1 {
		noun = "task"
	}
	return projectTasks{
		Scoped:      true,
		ProjectSlug: slug,
		Attention:   h.liveAttentionRows(ctx, slug),
		Heading:     fmt.Sprintf("%d %s", live, noun),
		Running:     view.Running,
		Groups:      groupRunning(view.Running, ""),
		Queued:      view.Queued,
		NextHref:    "/" + slug + "/workflows",
	}
}
