package web

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// repeatFailureBanner is how many failed attempts in a row make the banner say
// the task needs the operator when the attention cache has no item for it.
const repeatFailureBanner = 3

const taskTimeLayout = "Jan 2, 15:04"

func taskTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(taskTimeLayout)
}

// buildTaskPage assembles the Task page for taskID in the project at dir. It
// reports false when the task is unknown: no runs, and not in the tracker's
// active snapshot.
func (h *Handler) buildTaskPage(ctx context.Context, dir, slug, taskID string) (taskPageData, bool) {
	runs, _ := h.store.ListRunsFiltered(ctx, domain.RunListFilter{ProjectDir: dir, TaskID: taskID})
	var entries []TaskEntry
	if h.taskProvider != nil {
		entries = h.taskProvider.GetLoopTasks(dir)
	}
	var entry *TaskEntry
	for i := range entries {
		if entries[i].ID == taskID {
			entry = &entries[i]
		}
	}
	if len(runs) == 0 && entry == nil {
		return taskPageData{}, false
	}

	attempts, topLevel := h.attemptsFromRuns(ctx, runs)
	base := "/" + url.PathEscape(slug) + "/tasks/"

	title := h.taskTitlesFromRuns(runs)[taskID]
	if entry != nil && entry.Title != "" {
		title = entry.Title
	}
	if title == "" {
		title = taskID
	}

	var item *attention.Item
	if h.attentionProvider != nil {
		for _, it := range h.attentionProvider.AttentionSnapshot(dir).Items {
			if it.TaskID == taskID && it.Kind != attention.KindBudget {
				it := it
				item = &it
				break
			}
		}
	}

	data := taskPageData{
		Title: taskID, Project: slug, TaskID: taskID, TaskTitle: title,
		StatusURL: "/",
	}
	data.BannerPill, data.BannerCls, data.BannerText = taskBanner(item, entry, attempts, topLevel)

	// Attempts, with token totals summed over each attempt's step tree.
	var totalTokens int64
	var totalDur time.Duration
	for i, a := range attempts {
		tr := topLevel[i]
		var tokens int64
		if steps, err := h.flattenRun(ctx, tr.ID, 0, -1); err == nil {
			for _, s := range steps {
				tokens += s.InputTokens + s.OutputTokens
			}
		}
		totalTokens += tokens
		if !tr.CompletedAt.IsZero() {
			totalDur += tr.CompletedAt.Sub(tr.StartedAt)
		}
		pill, cls := outcomePill(domain.RunState(a.Outcome))
		note := ""
		if a.FailedStep != "" {
			note = tr.WorkflowName + " > " + a.FailedStep
		}
		data.Attempts = append(data.Attempts, taskAttemptRow{
			Num: a.AttemptNum, RunID: tr.ID,
			RunURL:  base + url.PathEscape(taskID) + "/runs/" + url.PathEscape(tr.ID),
			Started: taskTime(tr.StartedAt), Pill: pill, PillCls: cls, Note: note,
			Duration: attemptDuration(tr), Tokens: formatTokens(int(tokens)),
		})
	}
	if n := len(data.Attempts); n > 0 {
		data.LogsURL = data.Attempts[n-1].RunURL + "?tab=logs"
	}
	data.AttemptsEmpty = "No attempts yet. Cloche has not started this task."

	// Facts.
	trackerState := "not in the tracker's active list"
	if entry != nil {
		trackerState = entry.Status
		if trackerState == "" {
			trackerState = "open"
		}
	}
	trackerFact := taskFact{Label: "Tracker", Value: trackerState + " · "}
	if entry != nil && entry.Metadata["url"] != "" {
		trackerFact.Href, trackerFact.Link = entry.Metadata["url"], "open in tracker"
		data.TrackerURL = entry.Metadata["url"]
	} else {
		trackerFact.Href, trackerFact.Link = "/"+url.PathEscape(slug)+"/"+url.PathEscape(taskID), "open in console"
	}
	workflow, firstPicked := "none yet", "not yet"
	if len(topLevel) > 0 {
		workflow = topLevel[len(topLevel)-1].WorkflowName
		firstPicked = taskTime(topLevel[0].StartedAt)
	}
	data.Facts = []taskFact{
		{Label: "Task ID", Value: taskID, Mono: true},
		{Label: "Project", Value: slug},
		trackerFact,
		{Label: "Workflow", Value: workflow, Mono: true},
		{Label: "First picked up", Value: firstPicked},
		{Label: "Total so far", Value: fmt.Sprintf("%s · %s · %s tokens", plural(len(attempts), "attempt", "attempts"), totalDurationText(totalDur), formatTokens(int(totalTokens)))},
	}

	// Description: the tracker's text, paragraph by paragraph.
	if entry != nil {
		for _, p := range strings.Split(strings.ReplaceAll(entry.Description, "\r\n", "\n"), "\n\n") {
			if p = strings.TrimSpace(p); p != "" {
				data.Description = append(data.Description, p)
			}
		}
	}
	data.DescEmpty = len(data.Description) == 0

	data.Related = relatedTasks(entry, entries, base)
	data.RelatedEmpty = "No related tasks. This task has no parent, blocks nothing and has no siblings."
	data.History = h.taskHistory(ctx, dir, taskID, entry, item, attempts, topLevel)
	data.HistoryEmpty = "No history yet."

	if len(attempts) >= 2 {
		data.CompareURL = "/" + url.PathEscape(slug) + "/" + url.PathEscape(taskID)
	} else {
		data.CompareNote = "Compare needs at least two attempts."
	}
	data.Actions = h.taskActions(entry, workflow, topLevel)
	return data, true
}

// taskActions are the header buttons. A button the daemon cannot serve right
// now is disabled with the reason.
func (h *Handler) taskActions(entry *TaskEntry, workflow string, topLevel []*domain.Run) []taskAction {
	hasRuns := len(topLevel) > 0
	acts := []taskAction{
		{Label: "Run once", Key: "run-once"},
		{Label: "Release claim", Key: "release", Confirm: "Release the claim on this task? Cloche will stop working on it and the tracker will list it as open."},
		{Label: "Close in tracker", Key: "close", Confirm: "Close this task in the tracker? Cloche will not pick it up again."},
	}
	if hasRuns {
		acts[0].Workflow = workflow
	}
	// Stop is offered only while an attempt is active. It posts to the same
	// run stop endpoint as Cancel in the Tasks table.
	for i := len(topLevel) - 1; i >= 0; i-- {
		switch topLevel[i].State {
		case domain.RunStatePending, domain.RunStateRunning, domain.RunStateWaiting, domain.RunStateParked:
			acts = append([]taskAction{{Label: "Stop", Key: "stop",
				Confirm: stopConfirm,
				StopURL: "/api/runs/" + url.PathEscape(topLevel[i].ID) + "/stop"}}, acts...)
		default:
			continue
		}
		break
	}
	if h.taskProvider == nil {
		for i := range acts {
			if acts[i].StopURL != "" {
				continue
			}
			acts[i].Note = "The daemon's task provider is not connected, so actions are unavailable."
		}
		return acts
	}
	for i := range acts {
		switch acts[i].Key {
		case "release":
			if entry == nil || !entry.Assigned {
				acts[i].Note = "Cloche does not hold a claim on this task."
			}
		case "close":
			if entry == nil {
				acts[i].Note = "The tracker no longer lists this task as active."
			}
		}
	}
	return acts
}

func outcomePill(s domain.RunState) (string, string) {
	switch s {
	case domain.RunStateSucceeded:
		return "Passed", "p-ok"
	case domain.RunStateFailed:
		return "Failed", "p-bad"
	case domain.RunStateRunning:
		return "Running", "p-info"
	case domain.RunStateCancelled:
		return "Cancelled", "p-warn"
	case domain.RunStateWaiting, domain.RunStateParked, domain.RunStatePending:
		return "Waiting", "p-warn"
	}
	return string(s), "p-info"
}

// taskBanner derives the banner from the real needs-you item when there is
// one, otherwise from the failure history and the latest attempt's state.
func taskBanner(item *attention.Item, entry *TaskEntry, attempts []apiAttempt, top []*domain.Run) (pill, cls, text string) {
	claim := ""
	if entry != nil {
		if entry.Assigned {
			claim = " Cloche still holds the claim."
		} else {
			claim = " Cloche does not hold the claim."
		}
	}
	if item != nil {
		return "Needs you", "p-bad", strings.TrimRight(item.Reason, ".") + "." + claim
	}
	if len(attempts) == 0 {
		return "Waiting", "p-warn", "Queued behind other tasks. No attempt has started."
	}
	n := len(attempts)
	last := attempts[n-1]
	where := ""
	if last.FailedStep != "" {
		where = top[n-1].WorkflowName + " > " + last.FailedStep
	}
	switch domain.RunState(last.Outcome) {
	case domain.RunStateRunning:
		at := ""
		if len(top[n-1].ActiveSteps) > 0 {
			at = " at " + strings.Join(top[n-1].ActiveSteps, ", ")
		}
		return "Running", "p-info", fmt.Sprintf("Attempt %d is running%s.", n, at)
	case domain.RunStateWaiting, domain.RunStateParked, domain.RunStatePending:
		return "Waiting", "p-warn", fmt.Sprintf("Attempt %d is waiting for a poll or a reply.", n)
	case domain.RunStateSucceeded:
		return "Done", "p-ok", fmt.Sprintf("Attempt %d passed on %s.", n, taskTime(top[n-1].CompletedAt))
	case domain.RunStateCancelled:
		return "Cancelled", "p-warn", fmt.Sprintf("Attempt %d was cancelled.", n)
	}
	streak := 0
	for i := n - 1; i >= 0 && attempts[i].Outcome == string(domain.RunStateFailed); i-- {
		streak++
	}
	if streak >= repeatFailureBanner {
		return "Needs you", "p-bad", fmt.Sprintf("Failed %d times, most recently at %s. Cloche has stopped retrying.%s", streak, where, claim)
	}
	return "Failed", "p-bad", fmt.Sprintf("Attempt %d failed at %s.%s", n, where, claim)
}

// relatedTasks groups tasks from the tracker's active snapshot by the
// "parent" and "blocks" metadata keys. Relations to tasks that left the
// snapshot show with their id only.
func relatedTasks(entry *TaskEntry, all []TaskEntry, base string) []taskRelatedGroup {
	if entry == nil {
		return nil
	}
	byID := map[string]TaskEntry{}
	for _, e := range all {
		byID[e.ID] = e
	}
	rel := func(id string) taskRelated {
		e, ok := byID[id]
		title := e.Title
		if !ok || title == "" {
			title = "(not in the tracker's active list)"
		}
		pill, cls := trackerPill(e, ok)
		return taskRelated{ID: id, Title: title, URL: base + url.PathEscape(id), Pill: pill, PillCls: cls}
	}
	var groups []taskRelatedGroup
	parent := entry.Metadata["parent"]
	if parent != "" {
		r := rel(parent)
		done, total := 0, 0
		for _, e := range all {
			if e.Metadata["parent"] == parent {
				total++
				if e.Status == "closed" {
					done++
				}
			}
		}
		if total > 0 {
			r.Pill, r.PillCls = fmt.Sprintf("%d of %d done", done, total), "p-info"
		}
		groups = append(groups, taskRelatedGroup{Name: "Parent", Tasks: []taskRelated{r}})
	}
	var blocks []taskRelated
	for _, id := range strings.Split(entry.Metadata["blocks"], ",") {
		if id = strings.TrimSpace(id); id != "" {
			blocks = append(blocks, rel(id))
		}
	}
	if len(blocks) > 0 {
		groups = append(groups, taskRelatedGroup{Name: "Blocks", Tasks: blocks})
	}
	if parent != "" {
		var sibs []taskRelated
		for _, e := range all {
			if e.ID != entry.ID && e.Metadata["parent"] == parent {
				sibs = append(sibs, rel(e.ID))
			}
		}
		if len(sibs) > 0 {
			groups = append(groups, taskRelatedGroup{Name: "Same parent", Tasks: sibs})
		}
	}
	return groups
}

func trackerPill(e TaskEntry, known bool) (string, string) {
	switch {
	case !known:
		return "Unknown", "p-warn"
	case e.Status == "closed":
		return "Done", "p-ok"
	case e.Assigned || e.Status == "in-progress":
		return "Running", "p-info"
	}
	return "Waiting", "p-warn"
}

// taskHistory lists the task's events newest first: attempt starts and
// outcomes from the run store, the needs-you flag from the attention cache,
// the loop's current claim, and whatever the taskHistorySource knows.
func (h *Handler) taskHistory(ctx context.Context, dir, taskID string, entry *TaskEntry, item *attention.Item, attempts []apiAttempt, top []*domain.Run) []taskHistoryEvent {
	var ev []taskHistoryEvent
	add := func(at time.Time, text string, bad bool) {
		if !at.IsZero() {
			ev = append(ev, taskHistoryEvent{At: at, Time: taskTime(at), Text: text, Bad: bad})
		}
	}
	for i, a := range attempts {
		tr := top[i]
		add(tr.StartedAt, fmt.Sprintf("Attempt %d started", a.AttemptNum), false)
		switch domain.RunState(a.Outcome) {
		case domain.RunStateFailed:
			text := fmt.Sprintf("Attempt %d failed", a.AttemptNum)
			if a.FailedStep != "" {
				text += " at " + tr.WorkflowName + " > " + a.FailedStep
			}
			add(tr.CompletedAt, text, true)
		case domain.RunStateSucceeded:
			add(tr.CompletedAt, fmt.Sprintf("Attempt %d passed", a.AttemptNum), false)
		case domain.RunStateCancelled:
			add(tr.CompletedAt, fmt.Sprintf("Attempt %d was cancelled", a.AttemptNum), false)
		}
	}
	if item != nil {
		add(item.Since, "Flagged as needing you: "+strings.TrimRight(item.Reason, "."), true)
	}
	src := h.historySource
	if src == nil {
		src = logHistorySource{}
	}
	logged := src.ClaimEvents(ctx, dir, taskID)
	// The tracker's current claim is also in the log when the loop made it;
	// only show it separately when the log has no claim at that moment.
	if entry != nil && entry.Assigned && entry.AssignedAt != "" {
		if t, err := time.Parse(time.RFC3339, entry.AssignedAt); err == nil && !hasClaimNear(logged, t) {
			add(t, "Claimed by the cloche loop", false)
		}
	}
	ev = append(ev, logged...)
	sort.SliceStable(ev, func(i, j int) bool { return ev[i].At.Before(ev[j].At) })
	for i, j := 0, len(ev)-1; i < j; i, j = i+1, j-1 {
		ev[i], ev[j] = ev[j], ev[i]
	}
	return ev
}

func totalDurationText(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	return formatSmartDuration(d)
}

// attemptDuration is how long the attempt ran, or has run so far.
func attemptDuration(r *domain.Run) string {
	switch {
	case r.StartedAt.IsZero():
		return ""
	case r.CompletedAt.IsZero():
		return formatSmartDuration(time.Since(r.StartedAt))
	}
	return formatSmartDuration(r.CompletedAt.Sub(r.StartedAt))
}

// hasClaimNear reports whether events holds a claim within a minute of t.
func hasClaimNear(events []taskHistoryEvent, t time.Time) bool {
	for _, e := range events {
		if strings.HasPrefix(e.Text, "Claimed") {
			if d := e.At.Sub(t); d < time.Minute && d > -time.Minute {
				return true
			}
		}
	}
	return false
}

// stopConfirm is what the Stop button on the Task and Run pages asks first.
const stopConfirm = "Stop the running attempt for this task?"
