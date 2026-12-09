package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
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
}

// StatusSnapshot is what the Status page needs to draw "Running N of M slots".
type StatusSnapshot struct {
	Slots   int
	Running []StatusRunningRun
	Queued  []StatusQueuedRun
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
}

type statusQueuedRow struct {
	Pill, Detail, Target, CancelURL string
}

type statusView struct {
	Title    string
	Heading  string // "5 of 5 slots"
	Running  []statusRunRow
	Queued   []statusQueuedRow
	NextHref string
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
			Target: r.TaskID,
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
		parts := []string{q.TaskID, q.Project}
		if q.Qualifier != "" {
			parts[1] += " (" + q.Qualifier + ")"
		}
		parts = append(parts, "waiting "+formatWait(q.Waiting)+" for a slot")
		cancel := ""
		switch {
		case q.RunID != "":
			cancel = "/api/runs/" + url.PathEscape(q.RunID) + "/stop"
		case q.ProjectSlug != "" && q.TaskID != "":
			cancel = "/api/projects/" + url.PathEscape(q.ProjectSlug) + "/tasks/" + url.PathEscape(q.TaskID) + "/release"
		}
		v.Queued = append(v.Queued, statusQueuedRow{
			Pill:      fmt.Sprintf("Queued %d", i+1),
			Detail:    strings.Join(parts, " · "),
			Target:    q.TaskID,
			CancelURL: cancel,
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

func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	var snap StatusSnapshot
	if h.statusRuns != nil {
		snap = h.statusRuns.StatusRuns(r.Context())
	} else {
		snap = h.liveStatusRuns(r.Context())
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.pages["status"].ExecuteTemplate(w, "layout", buildStatusView(snap)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
