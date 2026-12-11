package web

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/attention"
)

// Row kinds of the Status page's "Needs attention" panel. They are the design's
// four sample kinds (docs/design/web-redesign.md, Status page item 2); every
// attention.Kind maps onto one of them (see attentionRowKind).
const (
	attnSystem        = "system"
	attnFailedRepeat  = "failed-repeat"
	attnWaiting       = "waiting"
	attnRepeatFailure = "repeat-failure"
)

// Notes shown on actions that have no destination yet.
const (
	noteNoComparePage = "The attempt comparison page is not built yet."
	noteNoLatestPage  = "The latest-run page is not built yet."
	noteNoSystemPage  = "The System page's container list is not built yet."
)

// attentionAction is one control on an attention row. Style "btn" is a
// bordered button (it changes something); "lnk" is a text control (it only
// takes the operator somewhere).
type attentionAction struct {
	Label   string
	Style   string // "btn" or "lnk"
	Act     string // client behaviour: "post", "reply", "run-once"; "" for a disabled control
	URL     string // endpoint the action posts to
	Confirm string // confirmation prompt; empty for none
	Note    string // why the control is disabled; non-empty disables it
	Key     string // attention item key, sent with mute
}

// attentionRow is the view model of one row of the panel.
type attentionRow struct {
	Kind    string
	Pill    string // pill text, e.g. "Failed 3 times"
	PillCls string // p-ok / p-warn / p-bad / p-info / p-mute
	Title   string
	Href    string // Task or Run page; empty for items with neither
	Reason  string
	TaskID  string // with Project, shown before the reason
	Project string // project slug
	Age     string
	Actions []attentionAction

	since time.Time
}

// attentionRowKind maps an attention.Kind to a panel row kind.
//
// The design has no row for stale-claim, long-poll or budget (CLOCHE-Q312), so
// they reuse the nearest existing pill and the item's own reason explains it.
func attentionRowKind(k attention.Kind) string {
	switch k {
	case attention.KindParked, attention.KindLongPoll:
		return attnWaiting
	case attention.KindRepeatFailure:
		return attnFailedRepeat
	case attention.KindStaleClaim, attention.KindBuiltinFailures:
		return attnRepeatFailure
	case attention.KindBudget:
		return attnSystem
	}
	return attnRepeatFailure
}

// formatAge renders how long ago an item started: "just now", "22m ago",
// "3h ago" or "18 days".
func formatAge(since, now time.Time) string {
	if since.IsZero() {
		return ""
	}
	d := now.Sub(since)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 48*time.Hour:
		return "1 day"
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

// buildAttentionRow turns one attention item into a panel row. slug is the
// item's project slug (used in URLs); taskTitle is the task's title when known.
func buildAttentionRow(it attention.Item, slug, taskTitle string, now time.Time) attentionRow {
	kind := attentionRowKind(it.Kind)
	row := attentionRow{Kind: kind, Reason: it.Reason, Age: formatAge(it.Since, now), since: it.Since}

	switch kind {
	case attnSystem:
		row.Pill, row.PillCls = "System", "p-warn"
	case attnWaiting:
		row.Pill, row.PillCls = "Waiting for you", "p-info"
	case attnFailedRepeat:
		row.Pill, row.PillCls = "Failed repeatedly", "p-bad"
		var n int
		if _, err := fmt.Sscanf(it.Reason, "%d consecutive", &n); err == nil && n > 0 {
			row.Pill = fmt.Sprintf("Failed %d times", n)
		}
	default:
		row.Pill, row.PillCls = "Repeat failure", "p-warn"
	}

	// Title: the task's title, else something that names the item.
	switch {
	case taskTitle != "":
		row.Title = taskTitle
	case it.Kind == attention.KindParked:
		row.Title = "Agent is waiting for your reply"
	case it.Kind == attention.KindBuiltinFailures:
		row.Title = strings.TrimPrefix(it.Key, string(attention.KindBuiltinFailures)+":") + " keeps failing"
	case it.Kind == attention.KindBudget:
		row.Title = "Daily usage cap exceeded"
	case it.TaskID != "":
		row.Title = it.TaskID
	default:
		row.Title = it.Reason
	}
	if it.TaskID != "" {
		row.TaskID, row.Project = it.TaskID, slug
	}

	switch {
	case it.TaskID != "":
		row.Href = "/" + url.PathEscape(slug) + "/" + url.PathEscape(it.TaskID)
	case it.RunID != "":
		row.Href = "/runs/" + url.PathEscape(it.RunID)
	}
	row.Actions = attentionActions(it, kind, slug)
	return row
}

// attentionActions lists the controls of a row: the kind's link-style action
// first (disabled until its page exists, CLOCHE-Q314), then one control per
// action the item itself offers, in display order. Item actions with no
// control here (resume, retry, logs) are left out.
func attentionActions(it attention.Item, kind, slug string) []attentionAction {
	var out []attentionAction
	switch kind {
	case attnSystem:
		out = append(out, attentionAction{Label: "Review containers", Style: "lnk", Note: noteNoSystemPage})
	case attnFailedRepeat:
		out = append(out, attentionAction{Label: "Compare attempts", Style: "lnk", Note: noteNoComparePage})
	case attnRepeatFailure:
		if it.Kind == attention.KindBuiltinFailures {
			out = append(out, attentionAction{Label: "Open latest", Style: "lnk", Note: noteNoLatestPage})
		}
	}

	proj := "/api/projects/" + url.PathEscape(slug)
	task := proj + "/tasks/" + url.PathEscape(it.TaskID)
	has := func(a string) bool {
		for _, x := range it.Actions {
			if x == a {
				return true
			}
		}
		return false
	}
	// Row actions in display order: the design's order, then the extras.
	if has("run-once") && it.TaskID != "" {
		out = append(out, attentionAction{Label: "Run once", Style: "btn", Act: "run-once", URL: task + "/run-once"})
	}
	if has("reply") && it.RunID != "" {
		out = append(out, attentionAction{Label: "Reply", Style: "btn", Act: "reply", URL: "/api/runs/" + url.PathEscape(it.RunID) + "/thread/reply"})
	}
	if has("release") && it.TaskID != "" {
		out = append(out, attentionAction{Label: "Release claim", Style: "btn", Act: "post", URL: task + "/release",
			Confirm: "Release the claim on " + it.TaskID + "?"})
	}
	if has("close") && it.TaskID != "" {
		out = append(out, attentionAction{Label: "Close in tracker", Style: "btn", Act: "post", URL: task + "/close",
			Confirm: "Close " + it.TaskID + " in the tracker?"})
	}
	// A parked run can always be cancelled (the stop endpoint accepts it).
	if (has("cancel") || it.Kind == attention.KindParked) && it.RunID != "" {
		out = append(out, attentionAction{Label: "Cancel run", Style: "btn", Act: "post", URL: "/api/runs/" + url.PathEscape(it.RunID) + "/stop",
			Confirm: "Cancel run " + it.RunID + "?"})
	}
	if has("mute") && it.Key != "" {
		out = append(out, attentionAction{Label: "Mute", Style: "btn", Act: "mute", URL: proj + "/attention/mute", Key: it.Key})
	}
	return out
}

// liveAttentionRows builds the panel from the cached attention snapshot of
// every project (never computing one on this request). project, when set,
// limits it to that project slug.
func (h *Handler) liveAttentionRows(ctx context.Context, project string) []attentionRow {
	if h.attentionProvider == nil {
		return nil
	}
	// The panel is best-effort: if projects cannot be listed it renders empty
	// rather than failing the whole Status page.
	dirs, _ := h.store.ListProjects(ctx)
	sort.Strings(dirs)
	slugs := projectSlugs(dirs)
	now := time.Now()

	var rows []attentionRow
	for _, dir := range dirs {
		if project != "" && slugs[dir] != project {
			continue
		}
		for _, it := range h.attentionProvider.AttentionSnapshot(dir).Items {
			title := ""
			if h.taskStore != nil && it.TaskID != "" {
				// A missing task only costs the title.
				if t, err := h.taskStore.GetTask(ctx, it.TaskID); err == nil && t != nil {
					title = t.Title
				}
			}
			rows = append(rows, buildAttentionRow(it, slugs[dir], title, now))
		}
	}
	// Longest-waiting first; items without a start time go last.
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i].since, rows[j].since
		if a.IsZero() != b.IsZero() {
			return !a.IsZero()
		}
		return a.Before(b)
	})
	return rows
}
