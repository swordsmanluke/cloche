package web

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/swordsmanluke/cloche/internal/module"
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
	Modules     []projectModule     // Modules tab
	Tasks       projectTasks        // Tasks tab
	// ModulesError replaces the table when the modules cannot be loaded.
	ModulesError string
}

// projectModule is one row of the Modules tab.
type projectModule struct {
	Name, Description string
	Workflows         []moduleChip // the module's exports
	Bound             int          // how many of them the project binds
	Requires          []string     // binaries, then env vars
}

// moduleChip links to one exported workflow's graph on the Workflows tab.
type moduleChip struct{ Name, Href string }

// BoundLabel says in words how much of the module the project binds.
func (m projectModule) BoundLabel() string {
	switch {
	case m.Bound == 0:
		return "Not bound"
	case m.Bound >= len(m.Workflows):
		return fmt.Sprintf("All %d bound", len(m.Workflows))
	}
	return fmt.Sprintf("%d of %d", m.Bound, len(m.Workflows))
}

// BoundClass is the pill's colour: only a fully bound module is not muted.
func (m projectModule) BoundClass() string {
	if m.Bound > 0 && m.Bound >= len(m.Workflows) {
		return "p-ok"
	}
	return "p-mute"
}

// RequiresText is the Requires cell: a dash when the module needs nothing.
func (m projectModule) RequiresText() string {
	if len(m.Requires) == 0 {
		return "—"
	}
	return strings.Join(m.Requires, " · ")
}

// moduleChips links each export. The module is part of the link because two
// modules may export the same names.
func moduleChips(slug, module string, exports ...string) []moduleChip {
	chips := make([]moduleChip, len(exports))
	for i, name := range exports {
		query := url.Values{"module": {module}, "workflow": {name}}
		chips[i] = moduleChip{Name: name, Href: "/" + url.PathEscape(slug) + "/workflows?" + query.Encode()}
	}
	return chips
}

// projectModules is one row per installed module of the project in dir, by
// name: the same modules the tab counts (projectModuleCount).
func projectModules(dir, slug string) ([]projectModule, error) {
	reg, err := module.Load(dir)
	if err != nil {
		return nil, err
	}
	bound := boundExports(dir, reg)
	var rows []projectModule
	names, mods := installedModules(reg)
	for _, name := range names {
		mod := mods[name]
		rows = append(rows, projectModule{
			Name:        name,
			Description: mod.Description,
			Workflows:   moduleChips(slug, name, mod.Exports...),
			Bound:       len(bound[name]),
			Requires:    slices.Concat(mod.Requires, mod.Credentials),
		})
	}
	return rows, nil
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
		{Key: projectTabTasks, Label: "Tasks", Href: base, Count: h.projectTaskCount(ctx, slug)},
		// The same count as the System page's Projects table.
		{Key: projectTabWorkflows, Label: "Workflows", Href: base + "/workflows", Count: projectWorkflowCount(dir)},
		{Key: projectTabModules, Label: "Modules", Href: base + "/modules", Count: projectModuleCount(dir)},
	}
	for i := range head.Tabs {
		head.Tabs[i].Current = head.Tabs[i].Key == tab
	}
	return head
}

// projectTaskCount is the Tasks tab's label count: what is live, meaning
// Needs attention plus Running plus queued, never the finished tasks.
func (h *Handler) projectTaskCount(ctx context.Context, slug string) int {
	t := h.projectTasks(ctx, slug)
	return len(t.Attention) + len(t.Running) + len(t.Queued)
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
	case projectTabTasks:
		if taskID == "" && slug != SystemProjectSlug {
			page = "project_tasks"
			data.Tasks = h.projectTasks(r.Context(), slug)
		}
	case projectTabWorkflows:
		page = "project_workflows"
		data.Workflows = h.projectWorkflows(r.Context(), dir, slug)
	case projectTabModules:
		page = "project_modules"
		var err error
		if data.Modules, err = projectModules(dir, slug); err != nil {
			data.ModulesError = modulesProblem(err)
		}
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
