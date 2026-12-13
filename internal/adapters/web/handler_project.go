package web

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/swordsmanluke/cloche/internal/module"
)

// The project pages: /{project} (Tasks), /{project}/workflows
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
	Repo        string              // the repository the Tasks tab is narrowed to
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

// projectHead builds the shared header; taskCount is the Tasks tab's label count.
func (h *Handler) projectHead(dir, slug, tab string, taskCount int) projectHead {
	head := projectHead{Slug: slug, Name: slug, Tab: tab}
	if slug == SystemProjectSlug {
		head.Name = SystemProjectLabel
		return head
	}
	head.Dir = homeRelative(dir)
	head.Running = h.loopStatusFn != nil && h.loopStatusFn(dir)

	base := "/" + url.PathEscape(slug)
	head.Tabs = []projectTab{
		{Key: projectTabTasks, Label: "Tasks", Href: base, Count: taskCount},
		// The same count as the System page's Projects table.
		{Key: projectTabWorkflows, Label: "Workflows", Href: base + "/workflows", Count: projectWorkflowCount(dir)},
		{Key: projectTabModules, Label: "Modules", Href: base + "/modules", Count: projectModuleCount(dir)},
	}
	for i := range head.Tabs {
		head.Tabs[i].Current = head.Tabs[i].Key == tab
	}
	return head
}

// renderProjectPage renders one tab of a resolved project.
// repo narrows the Tasks tab to one repository.
func (h *Handler) renderProjectPage(w http.ResponseWriter, r *http.Request, status int, dir, slug, tab, repo, loopError string) {
	tasks, taskCount := h.projectTasksFor(r.Context(), dir, slug, repo)
	tasks.RepoTabs = repoTabs(dir, slug, repo)
	head := h.projectHead(dir, slug, tab, taskCount)
	head.Error = loopError
	title := head.Name
	if dir != "" {
		title = filepath.Base(dir)
	}
	data := projectPage{Title: title, Head: head, ProjectSlug: slug, Repo: repo, Tasks: tasks}

	var page string
	switch tab {
	case projectTabTasks:
		page = "project_tasks"
	case projectTabWorkflows:
		page = "project_workflows"
		data.Workflows = h.workflowView(dir, slug)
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

// handleWorkflowBuildStatus tells the Building state's script whether to reload.
func (h *Handler) handleWorkflowBuildStatus(w http.ResponseWriter, r *http.Request) {
	dir, _, ok := h.resolveProjectDir(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(map[string]string{"state": h.workflowBuildStatus(dir)}); err != nil {
		log.Printf("web: writing workflow build status: %v", err)
	}
}
