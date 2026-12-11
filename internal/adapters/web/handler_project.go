package web

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
)

// The project pages: /{project} (Tasks, the console), /{project}/workflows
// and /{project}/modules, under one header (templates/project_head.html).

const (
	projectTabTasks     = "tasks"
	projectTabWorkflows = "workflows"
	projectTabModules   = "modules"
)

// projectTab is one entry of the tab row.
type projectTab struct {
	Key, Label, Href string
	Count            int
	Current          bool
}

// projectHead is what the shared project header draws.
type projectHead struct {
	Nav struct { // the site header; no project page is one of its items
		Title         string
		HeaderPickers bool
	}
	Slug    string
	Name    string
	Dir     string // empty for the System pseudo-project, which has no loop, tabs or removal
	Running bool   // the loop is running
	Tab     string // the current tab
	Tabs    []projectTab
	Error   string // a failed loop toggle
}

type projectPage struct {
	Title       string
	Head        projectHead
	ProjectSlug string
	TaskID      string
	Workflows   projectWorkflowData // Workflows tab
}

func (h *Handler) projectHead(ctx context.Context, dir, slug, tab string) projectHead {
	head := projectHead{Slug: slug, Name: slug, Tab: tab}
	if slug == SystemProjectSlug {
		head.Name = SystemProjectLabel
		return head
	}
	head.Dir = homeRelative(dir)
	head.Running = h.loopStatusFn != nil && h.loopStatusFn(dir)

	base := "/" + url.PathEscape(slug)
	head.Tabs = []projectTab{
		{Key: projectTabTasks, Label: "Tasks", Href: base, Count: h.projectTaskCount(ctx, dir)},
		// The same count as the System page's Projects table.
		{Key: projectTabWorkflows, Label: "Workflows", Href: base + "/workflows", Count: projectWorkflowCount(dir)},
		{Key: projectTabModules, Label: "Modules", Href: base + "/modules", Count: projectModuleCount(dir)},
	}
	for i := range head.Tabs {
		head.Tabs[i].Current = head.Tabs[i].Key == tab
	}
	return head
}

// projectTaskCount is the number of tasks the Tasks tab first lists. The
// console keeps the count in step as its stack changes.
func (h *Handler) projectTaskCount(ctx context.Context, dir string) int {
	s, err := h.buildTaskStack(ctx, dir, doneCursor{}, false, defaultDonePageSize, "")
	if err != nil {
		log.Printf("web: project page: counting tasks of %s: %v", dir, err)
		return 0
	}
	return len(s.NeedsYou) + len(s.Running) + len(s.Queued) + len(s.Done)
}

// renderProjectPage renders one tab of a resolved project.
func (h *Handler) renderProjectPage(w http.ResponseWriter, r *http.Request, status int, dir, slug, tab, taskID, loopError string) {
	head := h.projectHead(r.Context(), dir, slug, tab)
	head.Error = loopError
	title := head.Name
	if dir != "" {
		title = filepath.Base(dir)
	}
	data := projectPage{Title: title, Head: head, ProjectSlug: slug, TaskID: taskID}

	page := "console"
	switch tab {
	case projectTabWorkflows:
		page = "project_workflows"
		data.Workflows = h.projectWorkflows(r.Context(), dir, slug)
	case projectTabModules:
		page = "project_modules"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := h.pages[page].ExecuteTemplate(w, "layout", data); err != nil {
		log.Printf("web: project page %s: %v", slug, err)
	}
}

// handleProjectTab serves /{project}/workflows and /{project}/modules.
func (h *Handler) handleProjectTab(w http.ResponseWriter, r *http.Request, tab string) {
	dir, slug, ok := h.resolveProjectDir(w, r)
	if !ok {
		return
	}
	h.renderProjectPage(w, r, http.StatusOK, dir, slug, tab, "", "")
}
