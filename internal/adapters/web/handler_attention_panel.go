package web

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// Row kinds of the Status page's "Needs attention" panel. They are the design's
// four sample kinds (docs/design/web-redesign.md, Status page item 2); every
// attention.Kind maps onto one of them (see attentionRowKind).
const (
	attnSystem        = "system"
	attnFailedRepeat  = "failed-repeat"
	attnWaiting       = "waiting"
	attnRepeatFailure = "repeat-failure"
	attnMail          = "mail"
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
	Act     string // client behaviour: "post", "mute", "run-once"; "" for a disabled control
	URL     string // endpoint the action posts to
	Confirm string // confirmation prompt; empty for none
	Note    string // why the control is disabled; non-empty disables it
	Key     string // attention item key, sent with mute
}

// attentionLink is a text link on a row that goes to a page.
type attentionLink struct{ Label, Href string }

// attentionRow is the view model of one row of the panel.
type attentionRow struct {
	Kind     string
	Pill     string // pill text, e.g. "Failed 3 times"
	PillCls  string // p-ok / p-warn / p-bad / p-info / p-mute
	Title    string
	Href     string // Task or Run page; empty for items with neither
	LogsHref string // Logs tab of the task's latest attempt; empty when it has none
	Reason   string
	TaskID   string // with Project, shown before the reason
	Project  string // project slug
	Age      string
	Actions  []attentionAction
	// Repos are the repositories of the item's run, for a project's repo sub-tabs.
	Repos []string
	// Link is a plain link control (a mail row's "answer" or "open"); nil for none.
	Link *attentionLink

	since time.Time
}

// attentionRowKind maps an attention.Kind to a panel row kind.
//
// The design has no row for stale-claim, long-poll or budget (CLOCHE-Q312), so
// they reuse the nearest existing pill and the item's own reason explains it.
func attentionRowKind(k attention.Kind) string {
	switch k {
	case attention.KindLongPoll:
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
		row.Href = "/" + url.PathEscape(slug) + "/tasks/" + url.PathEscape(it.TaskID)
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
	if has("release") && it.TaskID != "" {
		out = append(out, attentionAction{Label: "Release claim", Style: "btn", Act: "post", URL: task + "/release",
			Confirm: "Release the claim on " + it.TaskID + "?"})
	}
	if has("close") && it.TaskID != "" {
		out = append(out, attentionAction{Label: "Close in tracker", Style: "btn", Act: "post", URL: task + "/close",
			Confirm: "Close " + it.TaskID + " in the tracker?"})
	}
	if has("cancel") && it.RunID != "" {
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
	var rows []attentionRow
	// Mail is daemon-wide, so it shows on the unfiltered panel only.
	if project == "" {
		rows = h.mailAttentionRows(ctx, time.Now())
	}
	if h.attentionProvider == nil {
		sortAttentionRows(rows)
		return rows
	}
	// The panel is best-effort: if projects cannot be listed it renders empty
	// rather than failing the whole Status page.
	dirs, _ := h.store.ListProjects(ctx)
	sort.Strings(dirs)
	slugs := projectSlugs(dirs)
	now := time.Now()

	repoCache := map[string][]string{}
	logs := h.newLogsLinker(ctx)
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
			row := buildAttentionRow(it, slugs[dir], title, now)
			row.Repos = h.repositoriesForRun(ctx, it.RunID, repoCache)
			row.LogsHref = logs.href(slugs[dir], it.TaskID)
			rows = append(rows, row)
		}
	}
	sortAttentionRows(rows)
	return rows
}

// sortAttentionRows puts the longest-waiting first; rows without a start time go last.
func sortAttentionRows(rows []attentionRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i].since, rows[j].since
		if a.IsZero() != b.IsZero() {
			return !a.IsZero()
		}
		return a.Before(b)
	})
}

// mailboxMessages is a mailbox with its messages.
type mailboxMessages struct {
	Box  domain.Mailbox
	Msgs []domain.MailMessage
}

// buildMailAttentionRows lists what waits on a person: each open question
// batch in a Q&A mailbox ("answer") and each thread of a general mailbox that
// ends in a message expecting a reply ("open").
func buildMailAttentionRows(boxes []mailboxMessages, now time.Time) []attentionRow {
	var rows []attentionRow
	add := func(box, subject, reason, label, id string, since time.Time) {
		rows = append(rows, attentionRow{
			Kind: attnMail, Pill: "Mail", PillCls: "p-warn", Title: subject,
			Reason: "@" + box + " · " + reason, Age: formatAge(since, now), since: since,
			Link: &attentionLink{Label: label, Href: mailboxHref(box) + "/" + url.PathEscape(id)},
		})
	}
	for _, b := range boxes {
		if b.Box.Type == domain.MailboxQA {
			for _, m := range b.Msgs {
				if m.Questions != nil && !m.Answered() {
					n := len(m.Questions.Questions)
					reason := fmt.Sprintf("%d questions waiting", n)
					if n == 1 {
						reason = "1 question waiting"
					}
					add(b.Box.Name, m.Subject, reason, "answer", m.ID, m.SentAt)
				}
			}
			continue
		}
		th := newMailThreads(b.Msgs)
		for _, id := range th.heads {
			chain, _ := th.chain(id)
			if !awaitingReply(chain) {
				continue
			}
			last := chain[len(chain)-1]
			add(b.Box.Name, chain[0].Subject, "expects a reply", "open", last.ID, last.SentAt)
		}
	}
	return rows
}

// mailAttentionRows reads the mailboxes and builds their rows. The panel is
// best-effort: a mail failure leaves the mail rows out.
func (h *Handler) mailAttentionRows(ctx context.Context, now time.Time) []attentionRow {
	if h.mail == nil {
		return nil
	}
	boxes, err := h.mail.ListMailboxes(ctx)
	if err != nil {
		log.Printf("web: attention mail: %v", err)
		return nil
	}
	var all []mailboxMessages
	for _, mb := range boxes {
		msgs, err := h.mail.ListMessages(ctx, mb.Name)
		if err != nil {
			log.Printf("web: attention mail %q: %v", mb.Name, err)
			continue
		}
		all = append(all, mailboxMessages{mb, msgs})
	}
	return buildMailAttentionRows(all, now)
}
