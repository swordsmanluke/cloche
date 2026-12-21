package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/logstream"
)

// runPageData is the view model of templates/run.html (the Run page, top half:
// header, outcome banner, facts and the Attempts table).
type runPageData struct {
	Title         string // page <title>; also picks the (absent) nav item
	HeaderPickers bool   // read by templates/header.html; always false here
	Project       string
	StatusURL     string
	TaskURL       string
	TaskID        string
	TaskTitle     string
	AttemptNum    int // the attempt this page shows
	BannerPill    string
	BannerCls     string
	BannerText    string
	Actions       []runAction
	Facts         []runFact
	Attempts      []runAttemptRow
	Steps         runStepsView
	AttemptID     string      // the attempt whose log the Logs tab reads
	LogsTab       bool        // ?tab=logs: the Logs tab is the selected one
	Live          bool        // the attempt is still running: the Logs tab follows its stream
	EndWord       string      // finished attempts: "failed", "succeeded", "cancelled"
	EndWhere      string      // "develop > test" when a step failed
	EndAt         string      // clock time the attempt ended, "15:04:05" UTC
	RepeatNote    string      // set when every attempt failed with the same first error
	Network       networkView // the network panel: the sidecar of this run, or the one line saying there is none
}

type runAction struct {
	Label string
	Href  string // a link when set, otherwise a button
	Note  string // why a button is disabled

	Key     string // data-action of a button that calls the daemon
	Confirm string // asked before the button's request is sent
	StopURL string // the run stop endpoint the button POSTs to
}

type runFact struct {
	Label string
	Value string
	Mono  bool
}

type runAttemptRow struct {
	Num         int
	RunID       string
	RunURL      string
	Current     bool
	Pill        string
	PillCls     string
	Step        string // "develop > test"
	FirstError  string
	Duration    string
	Tokens      string
	PromptUsed  string // "implement.md @ e0ad5d4"
	SameAsFirst bool   // first error equals the first row's, so repeats stand out
}

// runUnknown is shown for any fact the stores do not have.
const runUnknown = "unknown"

// maxFirstErrorLen bounds the first error shown in an Attempts row.
const maxFirstErrorLen = 200

// buildRunPage assembles the Run page for runID in the project at dir. It
// reports false when the run is unknown, belongs to another project, or
// belongs to another task than taskID.
func (h *Handler) buildRunPage(ctx context.Context, dir, slug, taskID, runID, step string, logsTab bool) (runPageData, bool) {
	run, err := h.store.GetRun(ctx, runID)
	if err != nil || run == nil || run.TaskID != taskID || run.ProjectDir != dir {
		return runPageData{}, false
	}
	// A child run belongs to the attempt of its top-level run.
	for run.ParentRunID != "" {
		parent, err := h.store.GetRun(ctx, run.ParentRunID)
		if err != nil || parent == nil {
			break
		}
		run = parent
	}

	// A task-less run has no task to list attempts from: the page shows the
	// run alone, under /{project}/runs/{run}.
	var runs []*domain.Run
	if taskID != "" {
		runs, _ = h.store.ListRunsFiltered(ctx, domain.RunListFilter{ProjectDir: dir, TaskID: taskID})
	}
	_, topLevel := h.attemptsFromRuns(ctx, runs)
	cur := -1
	for i, tr := range topLevel {
		if tr.ID == run.ID {
			cur = i
		}
	}
	if cur < 0 { // not listed (e.g. filtered out): show it as the only attempt
		topLevel, cur = []*domain.Run{run}, 0
	}

	title := h.taskTitlesFromRuns(runs)[taskID]
	if title == "" {
		title = taskID
	}
	taskURL := "/" + url.PathEscape(slug) + "/tasks/" + url.PathEscape(taskID)
	runsBase := taskURL + "/runs/"
	if taskID == "" {
		taskURL = ""
		runsBase = "/" + url.PathEscape(slug) + "/runs/"
		title = run.Title
		if title == "" {
			title = run.ID
		}
	}
	d := runPageData{
		Title: "Run", Project: slug, StatusURL: "/", TaskURL: taskURL,
		TaskID: taskID, TaskTitle: title, AttemptNum: cur + 1,
		AttemptID: run.AttemptID, LogsTab: logsTab,
	}
	d.Actions = []runAction{
		{Label: "Open task", Href: taskURL},
		{Label: "Run again", Note: "This action is not connected yet."},
	}
	if taskID == "" {
		d.Actions = d.Actions[1:] // no task to open
	}

	var rows []runAttemptSummary
	for _, tr := range topLevel {
		rows = append(rows, h.summarizeAttempt(ctx, tr))
	}
	for i, sm := range rows {
		pill, cls := outcomePill(domain.RunState(sm.state))
		d.Attempts = append(d.Attempts, runAttemptRow{
			Num: i + 1, RunID: sm.run.ID,
			RunURL:  runsBase + url.PathEscape(sm.run.ID),
			Current: i == cur, Pill: pill, PillCls: cls,
			Step: sm.stopped, FirstError: sm.firstError,
			Duration: sm.duration, Tokens: sm.tokens, PromptUsed: sm.prompt,
			SameAsFirst: i > 0 && sm.firstError != "" && sm.firstError == rows[0].firstError,
		})
	}
	if len(rows) > 1 && rows[0].firstError != "" {
		same := true
		for _, sm := range rows {
			same = same && sm.firstError == rows[0].firstError
		}
		if same {
			d.RepeatNote = fmt.Sprintf("The first error is identical on all %d attempts.", len(rows))
		}
	}

	sm := rows[cur]
	// Stop is offered while the attempt has something to stop, and posts to the
	// same run stop endpoint as the Task page's Stop.
	switch domain.RunState(sm.state) {
	case domain.RunStatePending, domain.RunStateRunning, domain.RunStateWaiting, domain.RunStateParked:
		d.Live = true
		d.Actions = append([]runAction{{Label: "Stop", Key: "stop",
			Confirm: fmt.Sprintf("%s This stops Attempt %d.", stopConfirm, d.AttemptNum),
			StopURL: "/api/runs/" + url.PathEscape(run.ID) + "/stop"}}, d.Actions...)
	default:
		d.EndWord, d.EndWhere = sm.state, sm.stopped
		if state := domain.RunState(sm.state); state == domain.RunStateSucceeded || state == domain.RunStateFailed || state == domain.RunStateCancelled {
			if !run.CompletedAt.IsZero() {
				d.EndAt = run.CompletedAt.UTC().Format("15:04:05")
			}
		}
	}
	d.BannerPill, d.BannerCls = outcomePill(domain.RunState(sm.state))
	d.BannerText = runBannerText(sm, rows, cur)
	d.Facts = []runFact{
		{"Workflow", run.WorkflowName, false},
		{"Run id", run.ID, true},
		{"Started", orUnknown(taskTime(run.StartedAt)), false},
		{"Duration", orUnknown(sm.duration), true},
		{"Tokens", sm.tokensFact, true},
		{"Container", h.containerFact(ctx, run), true},
		{"Base revision", orUnknown(shortRev(run.BaseSHA)), true},
	}
	d.Network = h.runNetworkView(dir, run.ID, run.AttemptID)
	data := h.collectRunSteps(ctx, run)
	runURL := runsBase + url.PathEscape(run.ID)
	d.Steps = buildRunStepsView(data.steps, data.detail, data.log, runURL, step,
		changesHref(slug))
	return d, true
}

// runAttemptSummary is what the page derives from one top-level run.
type runAttemptSummary struct {
	run        *domain.Run
	state      string // aggregate attempt state, as the Task page shows it
	stopped    string // "workflow > step" of the first failed step, else ""
	firstError string
	duration   string
	tokens     string
	tokensFact string
	prompt     string
}

func (h *Handler) summarizeAttempt(ctx context.Context, tr *domain.Run) runAttemptSummary {
	sm := runAttemptSummary{run: tr, state: taskAggregateStatus([]*domain.Run{tr}), duration: attemptDuration(tr)}
	if children, err := h.store.ListChildRuns(ctx, tr.ID); err == nil {
		sm.state = taskAggregateStatus(append([]*domain.Run{tr}, children...))
	}
	var tokens int64
	var agents []string
	var failed *apiStep
	if steps, err := h.flattenRun(ctx, tr.ID, 0, -1); err == nil {
		for i, s := range steps {
			tokens += s.InputTokens + s.OutputTokens
			if s.HasUsage && s.AgentName != "" && !containsString(agents, s.AgentName) {
				agents = append(agents, s.AgentName)
			}
			if failed == nil && (s.Result == "fail" || s.Result == "error") {
				failed = &steps[i]
			}
		}
	}
	sm.tokens = formatTokens(int(tokens))
	sm.tokensFact = sm.tokens + " · " + runUnknown
	if len(agents) > 0 {
		sort.Strings(agents)
		sm.tokensFact = sm.tokens + " · " + strings.Join(agents, ", ")
	} else if tokens == 0 {
		sm.tokensFact = "none recorded"
	}
	failStep := ""
	if failed != nil {
		failStep = failed.StepName
		sm.stopped = tr.WorkflowName + " > " + failStep
		sm.firstError = h.firstErrorLine(ctx, failed)
	}
	if sm.state == string(domain.RunStateFailed) && sm.firstError == "" {
		sm.firstError = firstErrorOf(tr.ErrorMessage)
		if sm.firstError == "" {
			sm.firstError = runUnknown
		}
	}
	sm.prompt = h.promptUsed(ctx, tr, failStep)
	return sm
}

// firstErrorLine is the first error line of the failed step's output.
func (h *Handler) firstErrorLine(ctx context.Context, s *apiStep) string {
	run, err := h.store.GetRun(ctx, s.RunID)
	if err != nil || run == nil {
		return ""
	}
	data, ok := h.readStepOutput(ctx, run, s.StepName, "", 0, 0)
	if !ok {
		return ""
	}
	return firstErrorOf(string(logstream.ParseClaudeStream(data)))
}

// firstErrorOf picks the first line that looks like an error, else the first
// non-empty line.
func firstErrorOf(text string) string {
	first := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if first == "" {
			first = line
		}
		l := strings.ToLower(line)
		if strings.Contains(l, "fail") || strings.Contains(l, "error") || strings.Contains(l, "panic") {
			return truncateRunes(line, maxFirstErrorLen)
		}
	}
	return truncateRunes(first, maxFirstErrorLen)
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// promptUsed is "file @ revision" from the context KV the executors record
// per step, preferring the failed step's prompt. Either half missing shows
// as unknown; no prompt recorded at all shows "unknown".
func (h *Handler) promptUsed(ctx context.Context, tr *domain.Run, failStep string) string {
	keys, err := h.store.ListContextKeys(ctx, tr.TaskID, tr.AttemptID, tr.ID)
	if err != nil || tr.AttemptID == "" {
		return runUnknown
	}
	sort.Strings(keys)
	prefix := ""
	for _, k := range keys {
		p, ok := strings.CutSuffix(k, ":prompt_file")
		if !ok {
			continue
		}
		if prefix == "" || p == tr.WorkflowName+":"+failStep {
			prefix = p
		}
	}
	if prefix == "" {
		return runUnknown
	}
	get := func(key string) string {
		if v, ok, err := h.store.GetContextKey(ctx, tr.TaskID, tr.AttemptID, tr.ID, prefix+key); err == nil && ok && v != "" {
			return v
		}
		return runUnknown
	}
	return get(":prompt_file") + " @ " + get(":prompt_rev")
}

// containerFact is "id · kept" or "id · removed".
func (h *Handler) containerFact(ctx context.Context, run *domain.Run) string {
	if run.ContainerID == "" {
		return "none recorded"
	}
	kept := "removed"
	if run.ContainerKept {
		kept = "kept"
	}
	return run.ContainerID + " · " + kept
}

func formatBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v, unit := scaleBytes(n)
	return fmt.Sprintf("%.1f %cB", v, unit)
}

// scaleBytes expresses n (1024 or more) in the largest 1024-based unit it fills.
func scaleBytes(n int64) (float64, byte) {
	v, i := float64(n)/1024, 0
	for v >= 1024 {
		v /= 1024
		i++
	}
	return v, "KMGTPE"[i]
}

// runBannerText is the plain-words outcome sentence for attempt cur.
func runBannerText(sm runAttemptSummary, all []runAttemptSummary, cur int) string {
	switch domain.RunState(sm.state) {
	case domain.RunStateSucceeded:
		return "This run passed on " + orUnknown(taskTime(sm.run.CompletedAt)) + "."
	case domain.RunStateRunning:
		if len(sm.run.ActiveSteps) > 0 {
			return "This run is still running, at " + strings.Join(sm.run.ActiveSteps, ", ") + "."
		}
		return "This run is still running."
	case domain.RunStateCancelled:
		return "This run was cancelled."
	case domain.RunStateWaiting, domain.RunStateParked, domain.RunStatePending:
		return "This run is waiting for a poll or a reply."
	}
	text := "This run failed."
	if sm.stopped != "" {
		text = "Stopped at " + sm.stopped + "."
		same := 0
		for _, o := range all {
			if o.stopped == sm.stopped && o.state == sm.state {
				same++
			}
		}
		if same > 1 && same == len(all) {
			text += fmt.Sprintf(" The same step failed on all %d attempts.", same)
		}
	}
	return text
}

func orUnknown(s string) string {
	if s == "" {
		return runUnknown
	}
	return s
}

func shortRev(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func containsString(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// handleRunPage serves the Run page, or a 404 for an unknown project or run.
func (h *Handler) handleRunPage(w http.ResponseWriter, r *http.Request, taskID, runID string) {
	dir, slug, ok := h.findProjectDir(r.Context(), r.PathValue("name"))
	var data runPageData
	if ok {
		data, ok = h.buildRunPage(r.Context(), dir, slug, taskID, runID, r.URL.Query().Get("step"), r.URL.Query().Get("tab") == "logs")
	}
	if !ok {
		http.Error(w, "run not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.page(r, "run").ExecuteTemplate(w, "layout", data); err != nil {
		fmt.Fprintf(w, "<!-- template error: %v -->", err)
	}
}

// taskLessRunPageID extracts the run id from "runs/{run}", the Run page of a
// run that has no task.
func taskLessRunPageID(sub string) (runID string, ok bool) {
	id, found := strings.CutPrefix(sub, "runs/")
	if !found || id == "" || strings.Contains(id, "/") {
		return "", false
	}
	return id, true
}

// runPageIDs extracts the task and run ids from "tasks/{task}/runs/{run}".
func runPageIDs(sub string) (taskID, runID string, ok bool) {
	parts := strings.Split(sub, "/")
	if len(parts) == 4 && parts[0] == "tasks" && parts[2] == "runs" && parts[1] != "" && parts[3] != "" {
		return parts[1], parts[3], true
	}
	return "", "", false
}

// runNetworkView is the network panel of a run: its sidecar, or none.
func (h *Handler) runNetworkView(dir, runID, attemptID string) networkView {
	src := h.networkSource()
	info, _ := src.Run(dir, runID)
	if info == nil && attemptID != "" {
		info, _ = src.Run(dir, attemptID)
	}
	return buildNetworkView(info)
}
