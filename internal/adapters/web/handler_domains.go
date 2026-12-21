package web

import (
	"log"
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domains"
)

// WithDomainsSource sets where the project page reads the "Domains requested"
// list from, and clears it. Nil shows none.
func WithDomainsSource(s domains.Store) HandlerOption {
	return func(h *Handler) { h.domainsStore = s }
}

type domainRow struct {
	Host, Workflow, Result string
	Refused                bool
	Count                  int
	First, Last            string
}

// domainWorkflow is one workflow's hosts and the line that turns them into an
// allowlist. The page only shows and copies it; nothing is written to a file.
type domainWorkflow struct {
	Name  string
	Hosts int
	Line  string
}

// domainsView is the "Domains requested" section of the project page.
type domainsView struct {
	Show      bool
	Recording bool
	Rows      []domainRow
	Workflows []domainWorkflow
	ClearURL  string
}

func domainTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05") }

// buildDomainsView is the section for a project's rows. It is shown when the
// project's switch is on or records exist (switching off leaves them until
// cleared), and absent otherwise.
func buildDomainsView(slug string, recording bool, rows []domains.Row) domainsView {
	v := domainsView{Recording: recording}
	if !recording && len(rows) == 0 {
		return v
	}
	v.Show = true
	v.ClearURL = "/system/projects/" + url.PathEscape(slug) + "/domains/clear"
	seen := map[string]bool{}
	var names []string
	for _, r := range rows {
		res := "looked up"
		if r.Decision != domains.None {
			res = string(r.Decision)
		}
		v.Rows = append(v.Rows, domainRow{Host: r.Host, Workflow: r.Workflow, Result: res,
			Refused: r.Decision == domains.Refused, Count: r.Count, First: domainTime(r.FirstSeen), Last: domainTime(r.LastSeen)})
		if !seen[r.Workflow] {
			seen[r.Workflow] = true
			names = append(names, r.Workflow)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		hosts := domains.HostsFor(rows, n)
		v.Workflows = append(v.Workflows, domainWorkflow{Name: n, Hosts: len(hosts), Line: domains.NetworkAllowLine(hosts)})
	}
	return v
}

func (h *Handler) domainsView(dir, slug string) domainsView {
	recording := config.RecordsDomains(dir)
	var rows []domains.Row
	if h.domainsStore != nil {
		var err error
		if rows, err = h.domainsStore.ListDomains(dir); err != nil {
			log.Printf("web: project page: listing requested domains of %s: %v", dir, err)
		}
	}
	return buildDomainsView(slug, recording, rows)
}

// handleClearDomains empties a project's domains-requested list and goes back
// to the project page. Whether recording is on is left alone.
func (h *Handler) handleClearDomains(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	dir, canonical, ok := h.findProjectDir(r.Context(), slug)
	if !ok || dir == "" {
		http.Error(w, "unknown project "+slug, http.StatusNotFound)
		return
	}
	if h.domainsStore != nil {
		if err := h.domainsStore.ClearDomains(dir); err != nil {
			http.Error(w, "could not clear the recorded domains: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	http.Redirect(w, r, "/"+url.PathEscape(canonical), http.StatusSeeOther)
}
