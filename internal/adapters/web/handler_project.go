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

	"github.com/swordsmanluke/cloche/internal/config"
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
	// Concurrency is the slot count the loop uses now (what starting it would
	// use while stopped); Note is the answer to a concurrency control press
	// that changed nothing.
	Concurrency int
	Note        string
	// Network is the summary of the network sidecars the project's runs had;
	// it renders nothing when none ever did.
	Network networkSummaryView
	// Domains is the "Domains requested" section; absent unless recording is on or records exist.
	Domains domainsView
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
	head.Concurrency = h.projectConcurrency(dir)
	head.Network = buildNetworkSummary(h.networkSource().Project(dir))
	head.Domains = h.domainsView(dir, slug)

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
	h.renderProjectPageWith(w, r, status, dir, slug, tab, repo, loopError, "")
}

func (h *Handler) renderProjectPageWith(w http.ResponseWriter, r *http.Request, status int, dir, slug, tab, repo, loopError, note string) {
	tasks, taskCount := h.projectTasksFor(r.Context(), dir, slug, repo)
	tasks.RepoTabs = repoTabs(dir, slug, repo)
	head := h.projectHead(dir, slug, tab, taskCount)
	head.Error = loopError
	head.Note = note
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
		// The graphs drawn under the modules: the same cached build as the
		// Workflows tab, narrowed to what modules export.
		data.Workflows = h.workflowView(dir, slug)
		data.Workflows.Workflows = slices.DeleteFunc(slices.Clone(data.Workflows.Workflows), func(w projectWorkflow) bool { return w.Kind != kindModule })
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := h.page(r, page).ExecuteTemplate(w, "layout", data); err != nil {
		log.Printf("web: project page %s: %v", slug, err)
	}
}

// renderProjectPageNote renders the Tasks tab with a message from a
// concurrency control press.
func (h *Handler) renderProjectPageNote(w http.ResponseWriter, r *http.Request, status int, dir, slug, errMsg, note string) {
	h.renderProjectPageWith(w, r, status, dir, slug, projectTabTasks, "", errMsg, note)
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

// minConcurrency is the fewest slots a loop can have.
const minConcurrency = 1

// projectConcurrency is the slot count of the project's running loop, which
// honours runtime changes and `cloche loop --max`; while the loop is stopped,
// the one starting it would use (.cloche/config.toml).
func (h *Handler) projectConcurrency(dir string) int {
	if h.occupancyProvider != nil {
		if occ, ok := h.occupancyProvider.LoopOccupancySnapshot(dir); ok && occ.MaxConcurrency > 0 {
			return occ.MaxConcurrency
		}
	}
	n := 0
	if cfg, err := config.Load(dir); err != nil {
		log.Printf("web: project page: loading config of %s: %v", dir, err)
	} else {
		n = cfg.Orchestration.Concurrency
	}
	return max(n, minConcurrency)
}

// handleProjectConcurrency raises or lowers (field action=increase|decrease)
// the concurrency of the project's running loop by one. The change is applied
// in the daemon at once and is not written to .cloche/config.toml. Active runs
// are never stopped. A plain form post is redirected back to the project page.
func (h *Handler) handleProjectConcurrency(w http.ResponseWriter, r *http.Request) {
	action := r.FormValue("action")
	if action != "increase" && action != "decrease" {
		http.Error(w, "action must be increase or decrease", http.StatusBadRequest)
		return
	}
	slug := r.PathValue("slug")
	dir, canonical, ok := h.findProjectDir(r.Context(), slug)
	if !ok || dir == "" {
		http.Error(w, "unknown project "+slug, http.StatusNotFound)
		return
	}
	render := func(status int, errMsg, note string) {
		h.renderProjectPageNote(w, r, status, dir, canonical, errMsg, note)
	}
	if h.setConcurrencyFn == nil {
		render(http.StatusNotImplemented, "Changing concurrency is not available here. Run `cloche loop --max N` in "+dir+".", "")
		return
	}
	if h.loopStatusFn == nil || !h.loopStatusFn(dir) {
		render(http.StatusConflict, "The loop is stopped, so there is nothing to change. Start the loop first; it then uses the concurrency in .cloche/config.toml.", "")
		return
	}
	cur := h.projectConcurrency(dir)
	next := cur + 1
	if action == "decrease" {
		next = cur - 1
	}
	if next < minConcurrency {
		render(http.StatusOK, "", fmt.Sprintf("Minimum reached: concurrency stays at %d.", minConcurrency))
		return
	}
	if err := h.setConcurrencyFn(r.Context(), dir, next); err != nil {
		render(http.StatusInternalServerError, fmt.Sprintf("Could not change the concurrency of %s: %v. Reload the page and try again.", slug, err), "")
		return
	}
	http.Redirect(w, r, "/"+url.PathEscape(canonical), http.StatusSeeOther)
}
