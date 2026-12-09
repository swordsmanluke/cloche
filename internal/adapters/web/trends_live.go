package web

import (
	"context"
	"log"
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
type liveTrends struct {
	store    ports.RunStore
	captures ports.CaptureStore
	history  *promptrev.HistoryCache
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
		return l.fallback.Trends(ctx, q)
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
	l.loadTokens(ctx, sel)

	d := computeTrends(trendsInput{Runs: sel, Edits: l.edits(sel, t), Now: t, Days: q.Days})
	d.Projects, d.Workflows = projects, workflows
	return d
}

// loadTokens fills Tokens for passed runs from their step captures.
func (l liveTrends) loadTokens(ctx context.Context, runs []trendRun) {
	if l.captures == nil {
		return
	}
	for i := range runs {
		if !runs[i].Passed {
			continue
		}
		steps, err := l.captures.GetCaptures(ctx, runs[i].ID)
		if err != nil {
			// Tokens are one KPI of several; leave this run's at zero.
			log.Printf("web: trends: loading captures for run %s: %v", runs[i].ID, err)
			continue
		}
		for _, s := range steps {
			if s.Usage != nil {
				runs[i].Tokens += s.Usage.InputTokens + s.Usage.OutputTokens
			}
		}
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
	for _, r := range sel {
		if r.ProjectDir != "" {
			seen[key{r.ProjectDir, r.Workflow}] = true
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
			out = append(out, fileEdits(l.history.History(k.dir, rel), rel, now.Location())...)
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
		out = append(out, trendEdit{File: filepath.Base(rel), OldRev: shortSHA(commits[i+1].SHA), NewRev: shortSHA(commits[i].SHA), At: at})
	}
	return out
}

// ---- computation (pure) ----

// trendRun is one finished top-level run reduced to what the page needs.
type trendRun struct {
	ID, ProjectDir, Workflow string
	Task                     string // task key; the run's own ID when it has no task
	Attempt                  string // attempt key; the run's own ID when it has none
	Done                     time.Time
	Duration                 time.Duration
	Passed                   bool
	Tokens                   int64 // tokens of a passed run
}

// trendEdit is one edit of a workflow, prompt or script file.
type trendEdit struct {
	File, OldRev, NewRev string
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
		PassRate: cur.passRate(), PassRatePrev: prev.passRate(),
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
		c := TrendsChange{File: e.File, OldRev: e.OldRev, NewRev: e.NewRev, At: e.At,
			PassBefore: before.passRate(), PassAfter: after.passRate(),
			AttemptsBefore: before.attemptsPerPassed(), AttemptsAfter: after.attemptsPerPassed(),
			TasksBefore: before.tasks, TasksAfter: after.tasks, Verdict: VerdictNoClearChange}
		if before.runs > 0 && after.runs > 0 && c.PassAfter-c.PassBefore >= betterByPoints {
			c.Verdict = VerdictBetter
		}
		d.Changes = append(d.Changes, c)
	}
	return d
}
