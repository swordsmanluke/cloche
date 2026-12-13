package web

import (
	"context"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/promptrev"
)

// Thresholds and windows of the Trends computation.
const (
	changeWindowDays = 7    // days compared before and after an edit
	betterByPoints   = 0.05 // pass-rate gain (0..1) that counts as "better"
)

// liveTrends computes the Trends page from stored runs. When the store has no
// finished run in the two periods it looks at, it answers with fallback (the
// sample data), so a fresh install still shows what the page will look like.
//
// Step performance and tokens by agent come from the same runs' step captures.
// Engine capacity and Host come from the samples the daemon records (see
// trends_history.go and internal/history).
type liveTrends struct {
	store    ports.RunStore
	captures ports.CaptureStore
	history  *promptrev.HistoryCache
	samples  ports.HistoryStore
	hosts    hostThresholds
	limits   TrendsThresholds // of the Engine capacity cards
	fallback TrendsProvider
	now      func() time.Time // nil means time.Now
}

func (l liveTrends) Trends(ctx context.Context, q TrendsQuery) TrendsData {
	now := time.Now
	if l.now != nil {
		now = l.now
	}
	t := now()
	since := startOfDay(t).AddDate(0, 0, -(2*q.Days - 1))
	runs, err := l.store.ListRuns(ctx, since)
	if err != nil {
		log.Printf("web: trends: listing runs, showing sample data: %v", err)
		d := l.fallback.Trends(ctx, q)
		d.WorkFailed = true // the overview shows the sample; a detail page says it could not load
		return d
	}

	var finished []trendRun
	dirs := map[string]bool{}
	for _, r := range runs {
		if tr, ok := toTrendRun(r); ok {
			finished = append(finished, tr)
			if r.ProjectDir != "" {
				dirs[r.ProjectDir] = true
			}
		}
	}
	if len(finished) == 0 {
		return l.fallback.Trends(ctx, q)
	}

	// Project picker: slugs, as in the console URLs.
	var dirList []string
	for d := range dirs {
		dirList = append(dirList, d)
	}
	sort.Strings(dirList)
	slugs := projectSlugs(dirList)
	slugDir := map[string]string{}
	var projects []string
	for _, d := range dirList {
		slugDir[slugs[d]] = d
		projects = append(projects, slugs[d])
	}
	sort.Strings(projects)
	for i := range finished {
		finished[i].Project = slugs[finished[i].ProjectDir]
	}
	wfSet := map[string]bool{}
	for _, r := range finished {
		wfSet[r.Workflow] = true
	}
	var workflows []string
	for w := range wfSet {
		workflows = append(workflows, w)
	}
	sort.Strings(workflows)

	// An unknown picker value is answered with empty lists-of-matches; the
	// handler then drops it and asks again.
	dir := slugDir[q.Project]
	if q.Project != "" && dir == "" {
		return TrendsData{Projects: projects, Workflows: workflows}
	}

	var sel []trendRun
	for _, r := range finished {
		if (dir == "" || r.ProjectDir == dir) && (q.Workflow == "" || r.Workflow == q.Workflow) {
			sel = append(sel, r)
		}
	}
	l.loadSteps(ctx, sel)

	d := computeTrends(trendsInput{Runs: sel, Edits: l.edits(sel, t), Now: t, Days: q.Days})
	d.Projects, d.Workflows = projects, workflows
	// Engine capacity follows the Project picker and Host only the period;
	// neither follows the Workflow picker.
	samples, err := l.loadSamples(ctx, t, q.Days)
	if err != nil {
		d.CapacityFailed, d.HostFailed = true, true
	} else {
		d.Capacity = computeCapacity(samples, dir, t, q.Days)
		d.Host = computeHost(samples, l.hosts, t, q.Days)
		l.limits.capacity(d.Capacity)
	}
	if err == nil && (d.Capacity == nil || d.Host == nil) {
		d.CollectingSince = l.collectingSince(ctx)
	}
	return d
}

// loadSteps fills each run's step executions and token counts from its step
// captures.
func (l liveTrends) loadSteps(ctx context.Context, runs []trendRun) {
	if l.captures == nil {
		return
	}
	for i := range runs {
		captures, err := l.captures.GetCaptures(ctx, runs[i].ID)
		if err != nil {
			// The rest of the page does not depend on this run's steps.
			log.Printf("web: trends: loading captures for run %s: %v", runs[i].ID, err)
			continue
		}
		runs[i].addCaptures(captures)
	}
}

// edits lists the revisions of the workflow, prompt and script files of the
// selected runs' workflows, read from git history. Files of workflows with no
// run in the selection are not looked at.
func (l liveTrends) edits(sel []trendRun, now time.Time) []trendEdit {
	if l.history == nil {
		return nil
	}
	type key struct{ dir, wf string }
	seen := map[key]bool{}
	slug := map[string]string{} // console slug of each project dir
	for _, r := range sel {
		if r.ProjectDir != "" {
			seen[key{r.ProjectDir, r.Workflow}] = true
			slug[r.ProjectDir] = r.Project
		}
	}
	var out []trendEdit
	done := map[string]bool{}
	for k := range seen {
		for _, rel := range workflowFiles(k.dir, k.wf) {
			if done[k.dir+"\x00"+rel] {
				continue
			}
			done[k.dir+"\x00"+rel] = true
			for _, e := range fileEdits(l.history.History(k.dir, rel), rel, now.Location()) {
				e.Project = slug[k.dir]
				out = append(out, e)
			}
		}
	}
	return out
}

// workflowFiles returns the project-relative files whose edits can change how a
// workflow behaves: the .cloche file defining it, the prompt files and the
// scripts its steps reference.
func workflowFiles(dir, workflow string) []string {
	var files []string
	clocheDir := filepath.Join(dir, ".cloche")
	// An unreadable .cloche directory just means no files to track edits of.
	entries, _ := os.ReadDir(clocheDir)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".cloche") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(clocheDir, e.Name()))
		if err != nil {
			continue
		}
		wfs, err := dsl.ParseAll(string(data))
		if err != nil { // a file that does not parse defines no workflow we can name
			continue
		}
		wf, ok := wfs[workflow]
		if !ok {
			continue
		}
		files = append(files, filepath.ToSlash(filepath.Join(".cloche", e.Name())))
		for _, step := range wf.Steps {
			if p, ok := promptrev.ResolveFile(step.Config["prompt"]); ok {
				files = append(files, p)
			}
			if run := strings.TrimSpace(step.Config["run"]); run != "" {
				// The script is the first word when it names a file in the project.
				script := strings.Fields(run)[0]
				script = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(script)), "./")
				if !filepath.IsAbs(script) && !strings.HasPrefix(script, "..") {
					if fi, err := os.Stat(filepath.Join(dir, script)); err == nil && fi.Mode().IsRegular() {
						files = append(files, script)
					}
				}
			}
		}
	}
	return files
}

// fileEdits turns a file's history (newest first) into edits: every commit
// that has an older one before it, so the file's first commit is not an edit.
func fileEdits(commits []promptrev.Commit, rel string, loc *time.Location) []trendEdit {
	var out []trendEdit
	for i := 0; i+1 < len(commits); i++ {
		at, err := time.ParseInLocation("2006-01-02", commits[i].Date, loc)
		if err != nil {
			continue
		}
		out = append(out, trendEdit{File: filepath.Base(rel), OldRev: shortSHA(commits[i+1].SHA), NewRev: shortSHA(commits[i].SHA), Title: commits[i].Message, At: at})
	}
	return out
}

// ---- computation (pure) ----

// trendRun is one finished top-level run reduced to what the page needs.
type trendRun struct {
	ID, ProjectDir, Workflow string
	Project                  string // console slug of ProjectDir; empty when unknown
	Task                     string // task key; the run's own ID when it has no task
	Attempt                  string // attempt key; the run's own ID when it has none
	Done                     time.Time
	Duration                 time.Duration
	Passed                   bool
	Tokens                   int64 // tokens of a passed run
	Steps                    []trendStepExec
	AgentTokens              map[string]int64 // a passed run's tokens by agent
}

// trendStepExec is one finished execution of a step.
type trendStepExec struct {
	Name     string
	Duration time.Duration
	Failed   bool
	Tokens   int64
}

// unknownAgent names the line of tokens whose agent was not recorded.
const unknownAgent = "unknown"

// addCaptures reduces a run's captures. A step is stored as a start row and a
// completion row; the completion row carries the result, the usage and (copied
// from the start row) the start time. A completion with no start time is a
// skipped step, which did not run.
func (r *trendRun) addCaptures(captures []*domain.StepExecution) {
	for _, c := range captures {
		var tokens int64
		if c.Usage != nil {
			tokens = c.Usage.InputTokens + c.Usage.OutputTokens
		}
		if r.Passed && tokens > 0 {
			agent := c.Usage.AgentName
			if agent == "" || agent == domain.UnattributedAgent {
				agent = unknownAgent
			}
			if r.AgentTokens == nil {
				r.AgentTokens = map[string]int64{}
			}
			r.AgentTokens[agent] += tokens
			r.Tokens += tokens
		}
		if c.CompletedAt.IsZero() || c.StartedAt.IsZero() {
			continue
		}
		r.Steps = append(r.Steps, trendStepExec{Name: c.StepName, Duration: c.CompletedAt.Sub(c.StartedAt),
			Failed: c.Result == "fail" || c.Result == "error" || c.Result == "timeout", Tokens: tokens})
	}
}

// trendEdit is one edit of a workflow, prompt or script file.
type trendEdit struct {
	File, OldRev, NewRev string
	Title, Project       string    // the commit's title and the project's console slug; empty when not known
	At                   time.Time // start of the day of the commit
}

type trendsInput struct {
	Runs  []trendRun // finished runs already narrowed to the pickers' selection
	Edits []trendEdit
	Now   time.Time
	Days  int
}

// toTrendRun reduces a stored run. Only top-level runs that ended passed or
// failed count: cancelled runs say nothing about the work, and child runs are
// part of their parent.
func toTrendRun(r *domain.Run) (trendRun, bool) {
	if r.ParentRunID != "" || r.CompletedAt.IsZero() {
		return trendRun{}, false
	}
	if r.State != domain.RunStateSucceeded && r.State != domain.RunStateFailed {
		return trendRun{}, false
	}
	t := trendRun{ID: r.ID, ProjectDir: r.ProjectDir, Workflow: r.WorkflowName, Done: r.CompletedAt,
		Duration: r.CompletedAt.Sub(r.StartedAt), Passed: r.State == domain.RunStateSucceeded,
		Task: r.ProjectDir + "\x00" + r.ID, Attempt: r.ID}
	if r.TaskID != "" {
		t.Task = r.ProjectDir + "\x00task\x00" + r.TaskID
	}
	if r.AttemptID != "" {
		t.Attempt = r.AttemptID
	}
	return t, true
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// stats is the summary of the runs in one window.
type stats struct {
	runs, passedRuns   int
	tasks, passedTasks int
	attempts           int // attempts of the passed tasks
	tokens             int64
	durations          []time.Duration
}

func (s stats) passRate() float64 {
	if s.runs == 0 {
		return 0
	}
	return float64(s.passedRuns) / float64(s.runs)
}

func (s stats) attemptsPerPassed() float64 {
	if s.passedTasks == 0 {
		return 0
	}
	return float64(s.attempts) / float64(s.passedTasks)
}

func (s stats) median() time.Duration {
	if len(s.durations) == 0 {
		return 0
	}
	d := append([]time.Duration(nil), s.durations...)
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	n := len(d)
	if n%2 == 1 {
		return d[n/2]
	}
	return (d[n/2-1] + d[n/2]) / 2
}

func (s stats) tokensPerPassed() int {
	if s.passedTasks == 0 {
		return 0
	}
	return int(s.tokens / int64(s.passedTasks))
}

// summarize covers runs completed in [from, to).
func summarize(runs []trendRun, from, to time.Time) stats {
	var s stats
	attempts := map[string]map[string]bool{}
	passed := map[string]bool{}
	for _, r := range runs {
		if r.Done.Before(from) || !r.Done.Before(to) {
			continue
		}
		s.runs++
		s.durations = append(s.durations, r.Duration)
		if attempts[r.Task] == nil {
			attempts[r.Task] = map[string]bool{}
		}
		attempts[r.Task][r.Attempt] = true
		if r.Passed {
			s.passedRuns++
			passed[r.Task] = true
			s.tokens += r.Tokens
		}
	}
	s.tasks, s.passedTasks = len(attempts), len(passed)
	for t := range passed {
		s.attempts += len(attempts[t])
	}
	return s
}

// computeTrends builds the page data. The period is the last Days calendar days
// ending with today; the previous period is the Days before it.
func computeTrends(in trendsInput) TrendsData {
	end := startOfDay(in.Now).AddDate(0, 0, 1) // exclusive
	start := end.AddDate(0, 0, -in.Days)
	prevStart := start.AddDate(0, 0, -in.Days)

	cur, prev := summarize(in.Runs, start, end), summarize(in.Runs, prevStart, start)
	d := TrendsData{KPIs: TrendsKPIs{
		PassRate: cur.passRate(), PassRatePrev: prev.passRate(), HasPrev: prev.runs > 0,
		AttemptsPerPassed: cur.attemptsPerPassed(), AttemptsPerPassedPrev: prev.attemptsPerPassed(),
		MedianDuration: cur.median(), MedianDurationPrev: prev.median(),
		TokensPerPassed: cur.tokensPerPassed(), TokensPerPassedPrev: prev.tokensPerPassed(),
	}}

	for day := start; day.Before(end); day = day.AddDate(0, 0, 1) {
		s := summarize(in.Runs, day, day.AddDate(0, 0, 1))
		d.Days = append(d.Days, TrendsDay{Date: day, PassRate: s.passRate(), NoData: s.runs == 0})
	}

	edits := append([]trendEdit(nil), in.Edits...)
	sort.Slice(edits, func(i, j int) bool { return edits[i].At.After(edits[j].At) })
	for _, e := range edits {
		if e.At.Before(start) || !e.At.Before(end) {
			continue
		}
		w := time.Duration(changeWindowDays) * 24 * time.Hour
		before := summarize(in.Runs, e.At.Add(-w), e.At)
		after := summarize(in.Runs, e.At, e.At.Add(w))
		c := TrendsChange{File: e.File, OldRev: e.OldRev, NewRev: e.NewRev, Title: e.Title, Project: e.Project, At: e.At,
			PassBefore: before.passRate(), PassAfter: after.passRate(),
			AttemptsBefore: before.attemptsPerPassed(), AttemptsAfter: after.attemptsPerPassed(),
			TasksBefore: before.tasks, TasksAfter: after.tasks, Verdict: VerdictNoClearChange}
		if before.runs > 0 && after.runs > 0 && c.PassAfter-c.PassBefore >= betterByPoints {
			c.Verdict = VerdictBetter
		}
		d.Changes = append(d.Changes, c)
	}
	d.DurationSeries, d.AttemptsSeries, d.TokensSeries = dailySeries(in.Runs, in.Now, in.Days)
	d.Steps = computeSteps(in.Runs, in.Now, in.Days)
	d.Agents = computeAgents(in.Runs, in.Now, in.Days)
	d.ByWorkflow = computeWorkflows(in.Runs, in.Now, in.Days)
	return d
}

// periodDay returns which day of the period ending today t falls on (0 is the
// oldest). Days of the period before are negative: -days to -1. ok is false
// for a time outside both periods.
func periodDay(t, now time.Time, days int) (int, bool) {
	t = t.In(now.Location())
	first := startOfDay(now).AddDate(0, 0, -(days - 1))
	// Rounded, because a day next to a clock change is not 24 hours long.
	i := int(math.Round(startOfDay(t).Sub(first).Hours() / 24))
	return i, i >= -days && i < days
}

// dailySeries is, for each day of the period ending today, the median task
// duration in seconds, the attempts per passed task and the tokens per passed
// task. A day on which no run finished has no data in any series; one with runs
// but no passed task has a duration only. Runs outside the period are dropped.
func dailySeries(runs []trendRun, now time.Time, days int) (duration, attempts, tokens []TrendsPoint) {
	byDay := make([][]trendRun, days)
	for _, r := range runs {
		if i, ok := periodDay(r.Done, now, days); ok && i >= 0 {
			byDay[i] = append(byDay[i], r)
		}
	}
	all := make([]stats, days)
	duration, attempts, tokens = make([]TrendsPoint, days), make([]TrendsPoint, days), make([]TrendsPoint, days)
	for i, rs := range byDay {
		all[i] = summarize(rs, time.Time{}, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC))
		attempts[i], tokens[i] = TrendsPoint{NoData: true}, TrendsPoint{NoData: true}
		if all[i].passedTasks > 0 {
			attempts[i] = TrendsPoint{Value: all[i].attemptsPerPassed()}
			tokens[i] = TrendsPoint{Value: float64(all[i].tokensPerPassed())}
		}
	}
	return medianPoints(all), attempts, tokens
}

// medianPoints is each day's median duration in seconds.
func medianPoints(days []stats) []TrendsPoint {
	out := make([]TrendsPoint, len(days))
	for i, d := range days {
		out[i] = TrendsPoint{Value: d.median().Seconds(), NoData: len(d.durations) == 0}
	}
	return out
}

// computeSteps summarizes each step that ran in the period, with its median
// time in the period before. Workflows are listed by name and their steps in
// the order they first ran.
func computeSteps(runs []trendRun, now time.Time, days int) []TrendsStep {
	type key struct{ project, workflow, name string }
	type acc struct {
		cur, prev stats
		daily     []stats
		failed    int
		tokens    int64
		attempts  int
		retries   int
	}
	ordered := append([]trendRun(nil), runs...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Done.Before(ordered[j].Done) })

	steps := map[key]*acc{}
	var keys []key
	for _, r := range ordered {
		day, ok := periodDay(r.Done, now, days)
		if !ok {
			continue
		}
		ran := map[string]bool{} // steps already executed in this run
		for _, e := range r.Steps {
			k := key{r.Project, r.Workflow, e.Name}
			repeat := ran[e.Name]
			ran[e.Name] = true
			a := steps[k]
			if a == nil {
				a = &acc{daily: make([]stats, days)}
				steps[k] = a
				keys = append(keys, k)
			}
			if day < 0 {
				a.prev.durations = append(a.prev.durations, e.Duration)
				continue
			}
			a.cur.durations = append(a.cur.durations, e.Duration)
			a.daily[day].durations = append(a.daily[day].durations, e.Duration)
			a.tokens += e.Tokens
			a.attempts++
			if repeat {
				a.retries++
			}
			if e.Failed {
				a.failed++
			}
		}
	}
	sort.SliceStable(keys, func(i, j int) bool {
		return keys[i].project+"\x00"+keys[i].workflow < keys[j].project+"\x00"+keys[j].workflow
	})

	var out []TrendsStep
	for _, k := range keys {
		a := steps[k]
		n := len(a.cur.durations)
		if n == 0 {
			continue // it only ran in the period before
		}
		s := TrendsStep{Project: k.project, Workflow: k.workflow, Name: k.name, Attempts: a.attempts, Retries: a.retries, Median: a.cur.median(), MedianPrev: a.prev.median(),
			FailureRate: float64(a.failed) / float64(n), Tokens: int(a.tokens), Trend: medianPoints(a.daily)}
		out = append(out, s)
	}
	return out
}

// computeAgents returns, for each agent and each day of the period, the tokens
// the agent used on the runs that passed that day divided by the tasks among
// them that it worked on.
func computeAgents(runs []trendRun, now time.Time, days int) []TrendsAgent {
	type acc struct {
		tokens []int64
		tasks  []map[string]bool
	}
	agents := map[string]*acc{}
	for _, r := range runs {
		day, ok := periodDay(r.Done, now, days)
		if !ok || day < 0 {
			continue
		}
		for name, tokens := range r.AgentTokens {
			a := agents[name]
			if a == nil {
				a = &acc{tokens: make([]int64, days), tasks: make([]map[string]bool, days)}
				agents[name] = a
			}
			if a.tasks[day] == nil {
				a.tasks[day] = map[string]bool{}
			}
			a.tasks[day][r.Task] = true
			a.tokens[day] += tokens
		}
	}
	var out []TrendsAgent
	for name, a := range agents {
		line := TrendsAgent{Name: name, Tokens: make([]TrendsPoint, days)}
		for i := range line.Tokens {
			if n := len(a.tasks[i]); n > 0 {
				line.Tokens[i] = TrendsPoint{Value: float64(a.tokens[i]) / float64(n)}
			} else {
				line.Tokens[i] = TrendsPoint{NoData: true}
			}
		}
		out = append(out, line)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// computeWorkflows summarizes each workflow of each project that had a run in
// the period or the one before, ordered by project then name. A workflow with
// no run in the period (it only ran before) is not listed.
func computeWorkflows(runs []trendRun, now time.Time, days int) []TrendsWorkflow {
	type key struct{ project, name string }
	groups := map[key][]trendRun{}
	for _, r := range runs {
		k := key{r.Project, r.Workflow}
		groups[k] = append(groups[k], r)
	}
	end := startOfDay(now).AddDate(0, 0, 1)
	start := end.AddDate(0, 0, -days)
	var out []TrendsWorkflow
	for k, rs := range groups {
		cur, prev := summarize(rs, start, end), summarize(rs, start.AddDate(0, 0, -days), start)
		if cur.runs == 0 {
			continue
		}
		out = append(out, TrendsWorkflow{Project: k.project, Name: k.name, Runs: cur.runs, Tasks: cur.tasks,
			PassRate: cur.passRate(), PassRatePrev: prev.passRate(), HasPrev: prev.runs > 0,
			Median: cur.median(), MedianPrev: prev.median(),
			AttemptsPerPassed: cur.attemptsPerPassed(), AttemptsPerPassedPrev: prev.attemptsPerPassed(),
			TokensPerPassed: cur.tokensPerPassed(), TokensPerPassedPrev: prev.tokensPerPassed()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Project != out[j].Project {
			return out[i].Project < out[j].Project
		}
		return out[i].Name < out[j].Name
	})
	return out
}
