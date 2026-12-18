package web

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/logstream"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/promptrev"
)

// Real data behind the Run page's steps table and step detail: steps and
// retries from the capture store, inputs from the step-input store, output
// from the step log files, wires from the workflow definition and the system
// log from the attempt's full.log.

const (
	// maxStepOutputLines bounds the lines shown for one step (the last ones).
	maxStepOutputLines = 2000
	// maxLogBytes bounds how much of a log file is parsed (the last bytes).
	maxLogBytes = 8 << 20
)

type runStepsData struct {
	steps []runStep
	infos map[string]stepInfo
	log   []daemonLine
}

func (d *runStepsData) detail(id string) stepInfo { return d.infos[id] }

// collectRunSteps gathers the steps of the attempt whose top-level run is root.
func (h *Handler) collectRunSteps(ctx context.Context, root *domain.Run) *runStepsData {
	d := &runStepsData{infos: map[string]stepInfo{}}
	ctx = withLiveSnapshot(ctx)
	used := map[string]bool{}
	d.addRun(ctx, h, root, true, 0, "", used)
	d.log = readDaemonLog(fullLogPath(root))
	return d
}

func uniqueStepID(used map[string]bool, parent, id string) string {
	if used[id] && parent != "" {
		id = parent + "." + id
	}
	for used[id] {
		id += "~"
	}
	used[id] = true
	return id
}

func runResultWord(r *domain.Run) (result string, running bool) {
	switch r.State {
	case domain.RunStateSucceeded:
		return "success", false
	case domain.RunStateFailed:
		return "fail", false
	case domain.RunStateCancelled:
		return "cancelled", false
	}
	return "", true
}

func runFinished(r *domain.Run) bool {
	_, running := runResultWord(r)
	return !running
}

// addRun appends run's workflow row (or just its steps when row is nil) and
// all steps beneath it, and returns the tokens used. A child run (isRoot
// false) has no row of its own: the parent step that spawned it is its row.
//
// Store read errors are logged and the page renders what it could load.
func (d *runStepsData) addRun(ctx context.Context, h *Handler, run *domain.Run, isRoot bool, depth int, parentID string, used map[string]bool) int {
	wf := h.loadWorkflowDef(run.ProjectDir, run.WorkflowName)
	rowIdx := -1
	stepDepth := depth
	if isRoot { // the attempt's top-level run gets its own workflow row
		rowID := uniqueStepID(used, "", run.WorkflowName)
		res, running := runResultWord(run)
		d.steps = append(d.steps, runStep{ID: rowID, Name: run.WorkflowName, Depth: depth, Kind: "workflow",
			Result: res, Running: running, Start: run.StartedAt, End: run.CompletedAt})
		d.infos[rowID] = stepInfo{Command: "workflow " + run.WorkflowName, Container: containerLabel(run)}
		rowIdx = len(d.steps) - 1
		stepDepth = depth + 1
		parentID = rowID
	}

	var caps []*domain.StepExecution
	if h.captures != nil {
		var err error
		if caps, err = h.captures.GetCaptures(ctx, run.ID); err != nil {
			log.Printf("web: loading step captures for run %s: %v", run.ID, err)
		}
	}
	entries := mergeCaptures(caps)
	children, err := h.store.ListChildRuns(ctx, run.ID)
	if err != nil {
		log.Printf("web: loading child runs of run %s: %v", run.ID, err)
	}
	consumed := map[string]bool{}
	of := map[string]int{}
	for _, e := range entries {
		of[e.StepName]++
	}
	seen := map[string]int{}
	var inputs ports.StepInputStore
	if sis, ok := h.store.(ports.StepInputStore); ok {
		inputs = sis
	}
	total := 0
	for i, e := range entries {
		seen[e.StepName]++
		try := seen[e.StepName]
		child := matchChildRun(e, children, consumed)
		s := runStep{Name: e.StepName, Depth: stepDepth, Result: e.Result, Running: e.Result == "",
			Start: e.StartedAt, End: e.CompletedAt, Kind: "script"}
		if of[e.StepName] > 1 {
			s.Try, s.Of = try, of[e.StepName]
		}
		id := e.StepName
		if s.Of > 1 {
			id = fmt.Sprintf("%s-%d", e.StepName, try)
		}
		s.ID = uniqueStepID(used, parentID, id)
		if e.HasUsage {
			s.Tokens = int(e.InputTokens + e.OutputTokens)
			s.Agent = e.AgentName
		}
		var in *domain.StepInput
		if inputs != nil {
			list, err := inputs.ListStepInputs(ctx, run.ID, e.StepName)
			if err != nil {
				log.Printf("web: loading step input for run %s step %s: %v", run.ID, e.StepName, err)
			}
			if len(list) > 0 {
				in = list[len(list)-1]
				if try-1 < len(list) {
					in = list[try-1]
				}
			}
		}
		var def *domain.Step
		if wf != nil {
			def = wf.Steps[e.StepName]
		}
		switch {
		case child != nil:
			s.Kind = "workflow"
		case in != nil && in.Kind == domain.StepInputPrompt, e.HasUsage, def != nil && def.Type == domain.StepTypeAgent:
			s.Kind = "agent"
		case in != nil && in.Kind == domain.StepInputPoll, def != nil && def.Type == domain.StepTypePoll:
			s.Kind = "poll"
		}
		s.Next = nextStep(wf, e, entries, i)
		info := h.stepInfoFor(ctx, run, wf, def, in, s)
		if child == nil { // a child run's output belongs to its own steps
			lines, trunc := readStepLines(h, ctx, run, e.StepName, try, of[e.StepName])
			s.ExitCode, s.HasExit = exitCodeOf(lines)
			info.Output, info.Truncated = markFailures(lines, s.Result == "fail" || s.Result == "error" || s.Result == "give-up"), trunc
		}
		d.infos[s.ID] = info
		d.steps = append(d.steps, s)
		at := len(d.steps) - 1
		total += s.Tokens
		if child != nil {
			sub := d.addRun(ctx, h, child, false, stepDepth+1, s.ID, used)
			d.steps[at].Tokens += sub
			total += sub
			d.steps[at].Next = ""
		}
	}

	if runFinished(run) && wf != nil {
		var missing []string
		for name := range wf.Steps {
			if of[name] == 0 {
				missing = append(missing, name)
			}
		}
		sort.Strings(missing)
		for _, name := range missing {
			def := wf.Steps[name]
			s := runStep{Name: name, Depth: stepDepth, Kind: string(def.Type)}
			if def.Type != domain.StepTypeAgent && def.Type != domain.StepTypePoll && def.Type != domain.StepTypeWorkflow {
				s.Kind = "script"
			}
			s.ID = uniqueStepID(used, parentID, name)
			d.steps = append(d.steps, s)
			d.infos[s.ID] = h.stepInfoFor(ctx, run, wf, def, nil, s)
		}
	}
	if rowIdx >= 0 {
		d.steps[rowIdx].Tokens = total
	}
	return total
}

func nextStep(wf *domain.Workflow, e stepEntry, entries []stepEntry, i int) string {
	if wf != nil && e.Result != "" {
		for _, w := range wf.Wiring {
			if w.From == e.StepName && w.Result == e.Result {
				return w.To
			}
		}
	}
	if i+1 < len(entries) {
		return entries[i+1].StepName
	}
	return ""
}

func containerLabel(run *domain.Run) string {
	if run.ContainerID == "" {
		return "none recorded"
	}
	return run.ContainerID
}

// stepInfoFor assembles a step's Input pane and revision note. in may be nil
// when the run recorded no input, wf and def when the workflow file is gone.
func (h *Handler) stepInfoFor(ctx context.Context, run *domain.Run, wf *domain.Workflow, def *domain.Step, in *domain.StepInput, s runStep) stepInfo {
	info := stepInfo{Container: containerLabel(run)}
	if wf != nil {
		if wf.Location == domain.LocationHost {
			info.WorkDir = run.ProjectDir
		} else {
			info.WorkDir = "/workspace"
		}
		var wires []string
		for _, w := range wf.Wiring {
			if w.From == s.Name {
				wires = append(wires, w.Result+" -> "+w.To)
			}
		}
		info.Wires = strings.Join(wires, ", ")
	}
	if info.WorkDir == "" {
		info.WorkDir = "not recorded"
	}
	if info.Wires == "" {
		info.Wires = "not recorded"
	}
	if def != nil {
		info.Command = def.Config["run"]
	}
	if in != nil {
		switch in.Kind {
		case domain.StepInputPrompt:
			info.Prompt = in.Content
		case domain.StepInputScript:
			cmd, env := parseScriptInput(in.Content)
			if cmd != "" {
				info.Command = cmd
			}
			info.EnvNames = env
		case domain.StepInputPoll:
			info.Command = strings.TrimSpace(in.Content)
		}
	}
	if s.Kind == "workflow" && info.Command == "" {
		info.Command = "workflow " + s.Name
	}
	if info.Command == "" {
		info.Command = "not recorded"
	}
	if run.AttemptID != "" {
		key := run.WorkflowName + ":" + s.Name
		get := func(k string) string {
			v, ok, err := h.store.GetContextKey(ctx, run.TaskID, run.AttemptID, run.ID, key+k)
			if err != nil {
				log.Printf("web: reading context key %s for run %s: %v", key+k, run.ID, err)
			}
			if err != nil || !ok {
				return ""
			}
			return v
		}
		if f := get(":prompt_file"); f != "" {
			info.PromptFile, info.RanRev = f, shortRev(get(":prompt_rev"))
			rev := h.fileRevision
			if rev == nil {
				rev = promptrev.GitRevision
			}
			info.CurrentRev = shortRev(rev(run.ProjectDir, f))
			if s.Kind == "agent" && info.Command == "not recorded" {
				info.Command = "agent (prompt from " + f + ")"
			}
		}
	}
	return info
}

// parseScriptInput reads back what stepinput.Script wrote: the command and
// the names of the environment variables.
func parseScriptInput(content string) (command string, env []string) {
	section := ""
	var cmd []string
	for _, line := range strings.Split(content, "\n") {
		switch {
		case strings.HasSuffix(line, ":") && !strings.HasPrefix(line, " "):
			section = line
			continue
		case !strings.HasPrefix(line, "  "):
			continue
		}
		v := strings.TrimPrefix(line, "  ")
		if v == "(none)" || v == "(empty)" {
			continue
		}
		switch section {
		case "command:":
			cmd = append(cmd, v)
		case "environment (CLOCHE_*):":
			name, _, _ := strings.Cut(v, "=")
			env = append(env, name)
		case "environment (other, names only):":
			env = append(env, strings.Fields(v)...)
		}
	}
	return strings.Join(cmd, "\n"), env
}

// loadWorkflowDef finds the workflow's current definition in the project's
// .cloche files; nil when it cannot be found or parsed. Errors are ignored on
// purpose: these are the project's current files, which may have moved or be
// mid-edit since the run, and the page then shows "not recorded".
func (h *Handler) loadWorkflowDef(dir, name string) *domain.Workflow {
	if dir == "" {
		return nil
	}
	// The user override directory replaces the project's, so it is searched
	// first; a user file defining name hides the project's definition.
	dirs := []string{filepath.Join(dir, ".cloche")}
	if u := config.UserDir(dir); u != "" {
		dirs = []string{u, dirs[0]}
	}
	for _, d := range dirs {
		entries, _ := os.ReadDir(d)
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".cloche") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(d, e.Name()))
			if err != nil {
				continue
			}
			if wfs, err := dsl.ParseAll(string(data)); err == nil {
				if wf, ok := wfs[name]; ok {
					return wf
				}
			}
		}
	}
	return nil
}

// readStepLines is the step's output as display lines (agent streams are
// rendered to text), limited to the last maxStepOutputLines.
func readStepLines(h *Handler, ctx context.Context, run *domain.Run, step string, try, of int) ([]string, bool) {
	data, ok := h.readStepOutput(ctx, run, step, "", try, of)
	if !ok {
		return nil, false
	}
	data = logstream.ParseClaudeStream(data)
	text := strings.TrimRight(string(data), "\r\n")
	if text == "" {
		return nil, false
	}
	lines := strings.Split(text, "\n")
	trunc := false
	if len(lines) > maxStepOutputLines {
		lines, trunc = lines[len(lines)-maxStepOutputLines:], true
	}
	return lines, trunc
}

var (
	failLineRe = regexp.MustCompile(`(?i)\b(fail|failed|failure|error|panic|fatal)\b|--- FAIL|exit (status|code) [1-9]`)
	exitCodeRe = regexp.MustCompile(`(?i)\bexit(?: status| code)?[: ]+(\d+)\b`)
)

// markFailures flags the first failure line and every line after it. A step
// that did not succeed but shows no recognisable failure line is flagged from
// its last line.
func markFailures(lines []string, failed bool) []outLine {
	out := make([]outLine, len(lines))
	first := -1
	if failed {
		for i, l := range lines {
			if failLineRe.MatchString(l) {
				first = i
				break
			}
		}
		if first < 0 && len(lines) > 0 {
			first = len(lines) - 1
		}
	}
	for i, l := range lines {
		out[i] = outLine{Text: l, Failed: first >= 0 && i >= first}
	}
	return out
}

func exitCodeOf(lines []string) (int, bool) {
	code, ok := 0, false
	for _, l := range lines {
		if m := exitCodeRe.FindStringSubmatch(l); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				code, ok = n, true
			}
		}
	}
	return code, ok
}

var daemonLineRe = regexp.MustCompile(`^\[([^\]]+)\] \[([^\]]+)\] ?(.*)$`)

// readDaemonLog parses a full.log ("[time] [type] text" lines). A missing or
// non-regular file yields no lines; unparsable lines are skipped.
func readDaemonLog(path string) []daemonLine {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		log.Printf("web: reading system log %s: %v", path, err)
		return nil
	}
	if len(data) > maxLogBytes {
		data = data[len(data)-maxLogBytes:]
	}
	var out []daemonLine
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		m := daemonLineRe.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		t, err := time.Parse(time.RFC3339, m[1])
		if err != nil {
			continue
		}
		out = append(out, daemonLine{Time: t, Source: m[2], Text: m[3]})
	}
	if err := sc.Err(); err != nil { // e.g. an over-long line: later lines are lost
		log.Printf("web: parsing system log %s: %v", path, err)
	}
	return out
}
