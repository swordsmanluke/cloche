package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"time"
)

// Step states of a run's progress segments.
const (
	StepDone    = "done"
	StepFailed  = "failed"
	StepCurrent = "current"
	StepTodo    = "todo"
)

// StatusRunningRun is one row of the Status page's Running table.
type StatusRunningRun struct {
	RunID       string // run id; Cancel posts to its stop endpoint
	TaskTitle   string
	TaskID      string
	Project     string
	Workflow    string
	Steps       []string // one state per step: StepDone, StepFailed, StepCurrent, StepTodo
	CurrentStep string
	InStep      time.Duration
	Attempt     int // 1 = first attempt
	Tokens      int
	// Repositories are the [[repositories]] names the run is attributed to;
	// a project's repo sub-tabs filter on them.
	Repositories []string
}

// StatusQueuedRun is one queued row below the Running table.
type StatusQueuedRun struct {
	RunID     string
	TaskID    string
	Project   string
	Qualifier string // e.g. "user-initiated"; shown after the project
	// ProjectSlug names the project in the release URL used to cancel a task
	// that is queued for capacity and has no run yet.
	ProjectSlug string
	Waiting     time.Duration
	// Repositories as on StatusRunningRun; empty while the task has no run.
	Repositories []string
}

// StatusSnapshot is what the Status page needs to draw "Running N of M slots".
type StatusSnapshot struct {
	Slots int
	// ProjectSlots is Slots per project slug, for the Project picker. When
	// nil, a picked project's slot count is not known and Slots is shown.
	ProjectSlots map[string]int
	Running      []StatusRunningRun
	Queued       []StatusQueuedRun
}

// StatusRunsProvider supplies the Running and queued sections of the Status
// page. Without WithStatusRuns the handler reads real daemon state (see
// liveStatusRuns).
type StatusRunsProvider interface {
	StatusRuns(ctx context.Context) StatusSnapshot
}

// WithStatusRuns overrides the Status page provider (tests; default is live data).
func WithStatusRuns(p StatusRunsProvider) HandlerOption {
	return func(h *Handler) { h.statusRuns = p }
}

// ---- view model ----

type statusSegment struct{ State, Title string }

type statusRunRow struct {
	Title, ID, Project, Workflow string
	Segments                     []statusSegment
	ProgressLabel                string // aria-label of the progress image
	ProgressText                 string // visible text under the segments
	CurrentStep, InStep          string
	AttemptLabel, AttemptClass   string
	Tokens                       string
	Target                       string // names the run in the cancel confirmation
	StopURL                      string // POST target of Cancel
	Repos                        []string
}

type statusQueuedRow struct {
	Pill, Target, Project, CancelURL string
	Detail                           string // follows the task id and project link
	Repos                            []string
}

// statusGroup is a run of rows under one Group-by heading; Name is empty
// when the table is not grouped.
type statusGroup struct {
	Name    string
	Href    string // the project page, when grouped by project
	Running []statusRunRow
}

type statusView struct {
	Title    string
	Heading  string // "5 of 5 slots"
	Running  []statusRunRow
	Groups   []statusGroup
	Queued   []statusQueuedRow
	NextHref string
}

// filterStatusSnapshot narrows the snapshot to one project slug ("" keeps all).
func filterStatusSnapshot(s StatusSnapshot, project string) StatusSnapshot {
	if project == "" {
		return s
	}
	out := StatusSnapshot{Slots: s.Slots}
	if n, ok := s.ProjectSlots[project]; ok {
		out.Slots = n
	}
	for _, r := range s.Running {
		if r.Project == project {
			out.Running = append(out.Running, r)
		}
	}
	for _, q := range s.Queued {
		if q.Project == project {
			out.Queued = append(out.Queued, q)
		}
	}
	return out
}

// groupRunning splits rows by the Group-by picker: "project" or "workflow"
// give one group per value, sorted by name; anything else is one unnamed group.
func groupRunning(rows []statusRunRow, groupBy string) []statusGroup {
	if len(rows) == 0 {
		return nil
	}
	if groupBy != "project" && groupBy != "workflow" {
		return []statusGroup{{Running: rows}}
	}
	idx := map[string]int{}
	var groups []statusGroup
	for _, r := range rows {
		name := r.Project
		if groupBy == "workflow" {
			name = r.Workflow
		}
		i, ok := idx[name]
		if !ok {
			i = len(groups)
			idx[name] = i
			g := statusGroup{Name: name}
			if groupBy == "project" && name != "" {
				g.Href = "/" + url.PathEscape(name)
			}
			groups = append(groups, g)
		}
		groups[i].Running = append(groups[i].Running, r)
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].Name < groups[j].Name })
	return groups
}

func buildStatusView(s StatusSnapshot) statusView {
	v := statusView{
		Title:    "Status",
		Heading:  fmt.Sprintf("%d of %d slots", len(s.Running), s.Slots),
		NextHref: "/system",
	}
	for _, r := range s.Running {
		row := statusRunRow{
			Title: r.TaskTitle, ID: r.TaskID, Project: r.Project, Workflow: r.Workflow,
			CurrentStep: r.CurrentStep, InStep: formatWait(r.InStep),
			Tokens: formatTokens(r.Tokens),
			Target: r.TaskID, Repos: r.Repositories,
		}
		if r.RunID != "" {
			row.StopURL = "/api/runs/" + url.PathEscape(r.RunID) + "/stop"
		}
		cur, failed := 0, 0
		for i, st := range r.Steps {
			row.Segments = append(row.Segments, statusSegment{State: st, Title: fmt.Sprintf("Step %d: %s", i+1, st)})
			if st == StepCurrent {
				cur = i + 1
			}
			if st == StepFailed {
				failed++
			}
		}
		row.ProgressLabel = fmt.Sprintf("Step %d of %d", cur, len(r.Steps))
		row.ProgressText = row.ProgressLabel
		if r.CurrentStep != "" {
			row.ProgressLabel += ", " + r.CurrentStep
		}
		if failed > 0 {
			row.ProgressLabel += fmt.Sprintf(", %d failed", failed)
			row.ProgressText += fmt.Sprintf(" · %d failed", failed)
		}
		if r.Attempt <= 1 {
			row.AttemptLabel, row.AttemptClass = "First attempt", "p-mute"
		} else {
			row.AttemptLabel, row.AttemptClass = fmt.Sprintf("Retry · attempt %d", r.Attempt), "p-warn"
		}
		v.Running = append(v.Running, row)
	}
	for i, q := range s.Queued {
		detail := " · waiting " + formatWait(q.Waiting) + " for a slot"
		if q.Qualifier != "" {
			detail = " (" + q.Qualifier + ")" + detail
		}
		cancel := ""
		switch {
		case q.RunID != "":
			cancel = "/api/runs/" + url.PathEscape(q.RunID) + "/stop"
		case q.ProjectSlug != "" && q.TaskID != "":
			cancel = "/api/projects/" + url.PathEscape(q.ProjectSlug) + "/tasks/" + url.PathEscape(q.TaskID) + "/release"
		}
		v.Queued = append(v.Queued, statusQueuedRow{
			Pill:      fmt.Sprintf("Queued %d", i+1),
			Project:   q.Project,
			Detail:    detail,
			Target:    q.TaskID,
			CancelURL: cancel,
			Repos:     q.Repositories,
		})
	}
	return v
}

// formatWait renders a duration as "45s", "3m" or "1h 05m".
func formatWait(d time.Duration) string {
	switch s := int(d.Seconds()); {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm", s/60)
	default:
		return fmt.Sprintf("%dh %02dm", s/3600, s%3600/60)
	}
}

// formatTokens renders a token count as "950" or "118.8k".
func formatTokens(n int) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}
	return fmt.Sprintf("%.1fk", float64(n)/1000)
}

// statusSnapshot is the running and queued runs of every project.
func (h *Handler) statusSnapshot(ctx context.Context) StatusSnapshot {
	if h.statusRuns != nil {
		return h.statusRuns.StatusRuns(ctx)
	}
	return h.liveStatusRuns(ctx)
}

func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	groupBy := r.URL.Query().Get("group")
	if !validGroupBy(groupBy) {
		groupBy = ""
	}
	snap := filterStatusSnapshot(h.statusSnapshot(r.Context()), project)
	st := h.engineStatus.EngineStatus(r.Context(), project)

	view := buildStatusView(snap)
	view.Groups = groupRunning(view.Running, groupBy)
	data := struct {
		statusView
		Strip         stripView
		HeaderPickers bool
		Projects      []string
		Project       string
		GroupBy       string
		GroupOpts     []struct{ Value, Label string }
		Attention     []attentionRow
		Scoped        bool   // a project's Tasks tab, never the Status page
		ProjectSlug   string // the Tasks tab's project
	}{view, buildStrip(st), true, st.Projects, project, groupBy, groupByOptions, h.liveAttentionRows(r.Context(), project), false, ""}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.pages["status"].ExecuteTemplate(w, "layout", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// groupByOptions are the Group-by picker's values; "" is the default (flat).
var groupByOptions = []struct{ Value, Label string }{
	{"", "Status"}, {"project", "Project"}, {"workflow", "Workflow"},
}

func validGroupBy(v string) bool {
	for _, o := range groupByOptions {
		if o.Value == v {
			return true
		}
	}
	return false
}
