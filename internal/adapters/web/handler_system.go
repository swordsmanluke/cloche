package web

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
)

// systemRowView is a row as the template and the toggle's JSON reply see it.
type systemRowView struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Dir         string `json:"dir"`
	Running     bool   `json:"running"` // the loop is running
	Idle        bool   `json:"idle"`    // no work running
	RightNow    string `json:"rightNow"`
	Concurrency string `json:"concurrency"`
	Tracker     string `json:"tracker"`
	Workflows   int    `json:"workflows"`
}

func newSystemRowView(r systemProjectRow) systemRowView {
	return systemRowView{Slug: r.Slug, Name: r.Slug, Dir: r.Dir, Running: r.LoopRunning, Idle: r.Running == 0,
		RightNow: r.RightNow(), Concurrency: fmt.Sprintf("%d of %d", r.SlotsUsed, r.SlotsMax),
		Tracker: r.Tracker, Workflows: r.Workflows}
}

// handleSystem renders the System page. Idle projects are hidden unless
// ?idle=1 (the no-JavaScript form of the "Show N idle projects" button), and
// only the largest retained containers are listed unless ?more=1.
func (h *Handler) handleSystem(w http.ResponseWriter, r *http.Request) {
	h.renderSystem(w, r, http.StatusOK, "")
}

// renderSystem renders the page; loopError reports a failed loop toggle.
func (h *Handler) renderSystem(w http.ResponseWriter, r *http.Request, status int, loopError string) {
	h.renderSystemWith(w, r, status, loopError, nil)
}

// renderSystemWith is renderSystem with the cleanup form showing what the
// owner typed (cleanupForm) instead of what is saved.
func (h *Handler) renderSystemWith(w http.ResponseWriter, r *http.Request, status int, loopError string, cleanupForm *cleanupFormValues) {
	projects, err := h.systemRows(r.Context())
	loadError := ""
	if err != nil {
		log.Printf("web: system page: %v", err)
		status, loadError = http.StatusInternalServerError, err.Error()
	}
	var rows []systemRowView
	idle := 0
	for _, p := range projects {
		v := newSystemRowView(p)
		if v.Idle {
			idle++
		}
		rows = append(rows, v)
	}
	retained := h.retainedSection(r.FormValue("more") == "1")
	retained.ShowIdle = r.FormValue("idle") == "1"
	data := map[string]any{
		"Title":     "System",
		"Header":    h.systemHeader(r.Host),
		"Count":     len(rows),
		"Rows":      rows,
		"IdleCount": idle,
		"ShowIdle":  r.FormValue("idle") == "1",
		"LoadError": loadError,
		"LoopError": loopError,
		"Retained":  retained,
		"Host":      h.hostSection(r.Context()),
		"Cleanup":   h.cleanupView(r.Context(), cleanupForm),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := h.page(r, "system").ExecuteTemplate(w, "layout", data); err != nil {
		log.Printf("web: system page: %v", err)
	}
}

// handleSystemLoop starts or stops a project's loop (form field
// action=start|stop; return=project and tab send a plain form post back to the
// project page it came from) with the same daemon calls as `cloche loop` and
// `cloche loop stop`. Stopping only halts new pickups. Scripted callers asking
// for JSON get the updated row or {"error": ...}; plain form posts are
// redirected back to the page, or get it with the error shown.
func (h *Handler) handleSystemLoop(w http.ResponseWriter, r *http.Request) {
	action := r.FormValue("action")
	if action != "start" && action != "stop" {
		http.Error(w, "action must be start or stop", http.StatusBadRequest)
		return
	}
	wantJSON := r.Header.Get("Accept") == "application/json"
	fromProject := r.FormValue("return") == "project"
	tab := r.FormValue("tab")
	if tab != projectTabWorkflows && tab != projectTabModules {
		tab = projectTabTasks
	}
	slug := r.PathValue("slug")
	fail := func(status int, msg string) {
		if !wantJSON {
			if dir, canonical, ok := h.findProjectDir(r.Context(), slug); fromProject && ok && dir != "" {
				h.renderProjectPage(w, r, status, dir, canonical, tab, "", msg)
				return
			}
			h.renderSystem(w, r, status, msg)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}

	dirs, slugs, err := h.systemProjectDirs(r.Context())
	if err != nil {
		fail(http.StatusInternalServerError, fmt.Sprintf("Could not %s the loop for %s: %v. Reload the page and try again.", action, slug, err))
		return
	}
	dir := ""
	for _, d := range dirs {
		if slugs[d] == slug {
			dir = d
		}
	}
	if dir == "" {
		fail(http.StatusNotFound, fmt.Sprintf("Unknown project %s. Reload the page to see the current projects.", slug))
		return
	}
	if h.orchestrateFn == nil || h.stopLoopFn == nil || h.loopStatusFn == nil {
		fail(http.StatusNotImplemented, fmt.Sprintf("Loop control is not available here. Run `cloche loop` or `cloche loop stop` in %s.", dir))
		return
	}

	switch {
	case action == "stop":
		err = h.stopLoopFn(r.Context(), dir)
	case !h.loopStatusFn(dir):
		// Skipped when already running (a stale page): enabling again would
		// replace the loop.
		_, err = h.orchestrateFn(r.Context(), dir)
	}
	if err != nil {
		command := "cloche loop"
		if action == "stop" {
			command = "cloche loop stop"
		}
		fail(http.StatusInternalServerError, fmt.Sprintf("Could not %s the loop for %s: %v. Run `%s` in %s to retry.", action, slug, err, command, dir))
		return
	}

	if wantJSON {
		row, err := h.systemRow(r.Context(), dir, slug)
		if err != nil {
			fail(http.StatusInternalServerError, fmt.Sprintf("The loop for %s changed, but its row could not be read: %v. Reload the page.", slug, err))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(newSystemRowView(row))
		return
	}
	dest := "/system"
	if r.FormValue("idle") == "1" {
		dest += "?idle=1"
	}
	if fromProject {
		dest = "/" + url.PathEscape(slug)
		if tab != projectTabTasks {
			dest += "/" + tab
		}
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}
