package web

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// View types of the Run page's lower half: the steps table and the step
// detail panel. The data behind them is gathered by run_steps_data.go; the
// view-building below is pure.

// runStepIndentPx is how far each level of child step is indented.
const runStepIndentPx = 20

type runStepRow struct {
	ID       string
	Name     string // "fix · try 1 of 2" for a retry
	IndentPx int
	Type     string // "script", "agent · claude", "workflow"
	Started  string
	Duration string
	BarPct   int // 0-100, relative to the longest step
	Result   string
	ResultCl string
	Tokens   string
	Selected bool
	URL      string // ?step= link, so a row works without script
	// Logs tab sidebar: the step's own name (no try suffix), which time it
	// ran under that name (1-based) and the hue its log lines carry.
	Base string
	Nth  int
	Hue  int
	Ran  bool
}

// logHues is how many step hues the stylesheet defines (.hue-0 ... .hue-N).
const logHues = 6

type runOutLine struct {
	No     int // 1-based line number; the step log carries no timestamps
	Text   string
	Failed bool
}

type runLogLine struct {
	Time   string
	Source string
	Text   string
}

type runStepDetail struct {
	ID          string
	Name        string
	Hidden      bool
	Result      string
	ResultCl    string
	Summary     string // "Script step · 09:19:15 to 09:20:03 · 48s · exit code 1 · next: fix"
	Path        string
	URL         string // absolute path + query that selects this step
	RanNote     string // "Ran with develop.cloche @ e0ad5d4. The current version is 4b1c9aa."
	ChangesURL  string
	Command     string
	WorkDir     string
	Container   string
	EnvSummary  string
	EnvNames    string
	Wires       string
	Prompt      string
	Output      []runOutLine
	OutputCount string // "8 lines"
	HasFailure  bool
	Running     bool // the step has started and not finished
	LogIntro    string
	Log         []runLogLine
}

type runStepsView struct {
	Rows    []runStepRow
	Details []runStepDetail
	// Missing is the requested step id that this run has no step for; the
	// page then selects nothing and explains what to do.
	Missing string
	Default string // URL that selects the default step, offered by the error
}

// runStep is one row of the steps table as the run store recorded it.
type runStep struct {
	ID       string
	Name     string
	Depth    int    // 0 is a top-level step; each child level adds one
	Kind     string // "script", "agent", "workflow" or "poll"
	Agent    string // set for agent steps
	Result   string // "success", "fail", "give-up", ... or "" for a step that did not run
	Running  bool   // started but not yet completed
	Try, Of  int    // retry position; Of is 0 for a step that does not retry
	Start    time.Time
	End      time.Time
	Tokens   int
	ExitCode int
	HasExit  bool
	Next     string // the step the result wired to
}

// outLine is one line of a step's captured output.
type outLine struct {
	Text   string
	Failed bool
}

// daemonLine is one line of the daemon's own log (the run's full.log).
type daemonLine struct {
	Time   time.Time
	Source string
	Text   string
}

// stepInfo is everything the detail panel shows about one step.
type stepInfo struct {
	Command    string
	WorkDir    string
	Container  string
	EnvNames   []string
	Wires      string
	Prompt     string // the full prompt as sent, agent steps only
	PromptFile string
	RanRev     string
	CurrentRev string
	Output     []outLine
	Truncated  bool // the output was cut to the last maxStepOutputLines lines
}

func stepResultPill(s runStep) (string, string) {
	if s.Running {
		return "running", "p-info"
	}
	switch s.Result {
	case "success":
		return "success", "p-ok"
	case "fail", "error":
		return s.Result, "p-bad"
	case "give-up":
		return "give-up", "p-warn"
	case "":
		return "not run", "p-mute"
	}
	return s.Result, "p-mute"
}

func stepTypeLabel(s runStep) string {
	switch s.Kind {
	case "agent":
		if s.Agent != "" {
			return "agent · " + s.Agent
		}
		return "agent"
	case "workflow":
		return "workflow"
	case "poll":
		return "poll"
	}
	return "script"
}

func stepDisplayName(s runStep) string {
	if s.Of > 1 {
		return fmt.Sprintf("%s · try %d of %d", s.Name, s.Try, s.Of)
	}
	return s.Name
}

func clockTime(t time.Time) string { return t.Format("15:04:05") }

// pickSelectedStep is the step shown on load: the requested one if it exists;
// with no request, the first failed step, else the first step. A request for
// a step that does not exist selects nothing ("") so the page can say so.
func pickSelectedStep(steps []runStep, want string) string {
	first := ""
	failed := ""
	for _, s := range steps {
		if first == "" {
			first = s.ID
		}
		if s.ID == want {
			return s.ID
		}
		if failed == "" && s.Result == "fail" && s.Kind != "workflow" {
			failed = s.ID
		}
	}
	if want != "" {
		return ""
	}
	if failed != "" {
		return failed
	}
	return first
}

// buildRunStepsView turns the steps of a run into the table rows and detail
// panels. selected is the requested step id.
func buildRunStepsView(steps []runStep, detail func(string) stepInfo,
	daemonLog []daemonLine, pageURL, selected, changesURL string) runStepsView {
	var v runStepsView
	var longest time.Duration
	for _, s := range steps {
		if d := s.End.Sub(s.Start); !s.Running && s.Result != "" && d > longest {
			longest = d
		}
	}
	sel := pickSelectedStep(steps, selected)
	if selected != "" && sel == "" {
		v.Missing = selected
		v.Default = pageURL
	}
	pathOf := map[int]string{}
	nth := map[string]int{}
	hue := map[string]int{}
	for _, s := range steps {
		pill, cls := stepResultPill(s)
		row := runStepRow{
			ID: s.ID, Name: stepDisplayName(s), IndentPx: s.Depth * runStepIndentPx,
			Type: stepTypeLabel(s), Result: pill, ResultCl: cls, Selected: s.ID == sel,
			URL: pageURL + "?step=" + url.QueryEscape(s.ID),
		}
		nth[s.Name]++
		if _, ok := hue[s.Name]; !ok {
			hue[s.Name] = len(hue) % logHues
		}
		// A workflow row is a container of steps: it has no log lines of its own.
		row.Base, row.Nth, row.Hue, row.Ran = s.Name, nth[s.Name], hue[s.Name], (s.Result != "" || s.Running) && s.Kind != "workflow"
		d := runStepDetail{
			ID: s.ID, Name: row.Name, Hidden: s.ID != sel, Result: pill, ResultCl: cls,
			URL: row.URL, ChangesURL: changesURL,
		}
		pathOf[s.Depth] = s.Name
		parts := make([]string, 0, s.Depth+1)
		for i := 0; i <= s.Depth; i++ {
			parts = append(parts, pathOf[i])
		}
		d.Path = strings.Join(parts, " > ")
		if s.Of > 1 {
			d.Path += fmt.Sprintf(" (try %d)", s.Try)
		}
		kind := strings.ToUpper(stepTypeLabel(s)[:1]) + stepTypeLabel(s)[1:]
		if i := strings.Index(kind, " ·"); i > 0 {
			kind = kind[:i]
		}
		ran := s.Result != "" || s.Running
		switch {
		case !ran:
			row.Started, row.Duration, row.Tokens = "—", "—", "—"
			d.Summary = kind + " step · did not run"
		default:
			row.Started, row.Duration, row.Tokens = clockTime(s.Start), "—", "—"
			d.Summary = fmt.Sprintf("%s step · started %s", kind, clockTime(s.Start))
			if !s.Running && !s.End.IsZero() {
				row.Duration = formatDuration(s.Start, s.End)
				if longest > 0 {
					row.BarPct = int(float64(s.End.Sub(s.Start)) / float64(longest) * 100)
				}
				d.Summary = fmt.Sprintf("%s step · %s to %s · %s", kind, clockTime(s.Start), clockTime(s.End), row.Duration)
			}
			if s.Tokens > 0 {
				row.Tokens = formatTokens(s.Tokens)
			}
			if s.HasExit {
				d.Summary += fmt.Sprintf(" · exit code %d", s.ExitCode)
			}
			if s.Next != "" {
				d.Summary += " · next: " + s.Next
			}
		}
		info := detail(s.ID)
		d.Command, d.WorkDir, d.Container, d.Wires, d.Prompt = info.Command, info.WorkDir, info.Container, info.Wires, info.Prompt
		if info.PromptFile != "" {
			switch {
			case info.RanRev != "" && info.RanRev == info.CurrentRev:
				d.RanNote = fmt.Sprintf("Ran with %s @ %s, which is still the current version.", info.PromptFile, info.RanRev)
				d.ChangesURL = ""
			default:
				d.RanNote = fmt.Sprintf("Ran with %s @ %s. The current version is %s.", info.PromptFile, orUnknown(info.RanRev), orUnknown(info.CurrentRev))
			}
		}
		if n := len(info.EnvNames); n > 0 {
			d.EnvSummary = fmt.Sprintf("%d variables, show names", n)
			d.EnvNames = strings.Join(info.EnvNames, ", ")
		}
		for i, l := range info.Output {
			d.Output = append(d.Output, runOutLine{No: i + 1, Text: l.Text, Failed: l.Failed})
			d.HasFailure = d.HasFailure || l.Failed
		}
		d.Running = s.Running
		d.OutputCount = fmt.Sprintf("%d lines", len(d.Output))
		if len(d.Output) == 1 {
			d.OutputCount = "1 line"
		}
		if info.Truncated {
			d.OutputCount += " (last " + fmt.Sprint(maxStepOutputLines) + " shown)"
		}
		if ran {
			until := "until the step ends"
			if !s.End.IsZero() {
				until = "to " + clockTime(s.End)
			}
			d.LogIntro = fmt.Sprintf("Cloche's own log lines from %s %s, all sources.", clockTime(s.Start), until)
			for _, l := range daemonLog {
				if !l.Time.Before(s.Start) && (s.End.IsZero() || !l.Time.After(s.End)) {
					d.Log = append(d.Log, runLogLine{Time: clockTime(l.Time.In(s.Start.Location())), Source: l.Source, Text: l.Text})
				}
			}
		} else {
			d.LogIntro = "This step did not run, so there is no log window."
		}
		v.Rows = append(v.Rows, row)
		v.Details = append(v.Details, d)
	}
	return v
}
