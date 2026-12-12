package features_test

import (
	"context"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/logstream"
)

func init() { registerScenarios(initRunPageRunningOutputScenarios) }

// Step definitions for run_page_running_output.feature. Each scenario seeds a
// real store and the real log broadcaster the way the daemon fills them while
// an attempt runs (container steps stream lines to the broadcaster and only
// get a log file when the run ends; host steps write their log file as they
// go), then opens the Run page through the real handler and reads the step
// detail the page renders for the selected step.

type runningOutputWorld struct {
	w      *runPageWorld
	bc     *logstream.Broadcaster
	run    string
	detail string // the step detail pane of the selected step
}

func (o *runningOutputWorld) begin(state domain.RunState) (*domain.Run, error) {
	o.w = &runPageWorld{}
	activeRunPage = o.w
	o.bc = logstream.NewBroadcaster()
	o.w.opts = []web.HandlerOption{web.WithLogBroadcaster(o.bc)}
	r, err := o.w.seed(state, false)
	if err != nil {
		return nil, err
	}
	o.run = r.ID
	o.bc.Start(r.ID)
	return r, nil
}

func (o *runningOutputWorld) capture(runID, step string, done bool) error {
	ex := &domain.StepExecution{StepName: step, StartedAt: time.Date(2026, 11, 19, 9, 1, 0, 0, time.UTC)}
	if done {
		ex.Result, ex.CompletedAt = "success", ex.StartedAt.Add(time.Minute)
	}
	return o.w.store.SaveCapture(context.Background(), runID, ex)
}

// stream publishes one line the way the daemon does for a step in a container.
func (o *runningOutputWorld) stream(runID, step, line string) {
	o.bc.Publish(runID, logstream.LogLine{Timestamp: time.Now().Format(time.RFC3339), Type: "llm", Content: line, StepName: step, RunID: runID})
}

func (o *runningOutputWorld) containerStep(step, out string) error {
	if _, err := o.begin(domain.RunStateRunning); err != nil {
		return err
	}
	if err := o.capture(o.run, step, true); err != nil {
		return err
	}
	o.stream(o.run, step, out)
	return nil
}

func (o *runningOutputWorld) hostStep(step, out string) error {
	r, err := o.begin(domain.RunStateRunning)
	if err != nil {
		return err
	}
	if err := o.capture(o.run, step, true); err != nil {
		return err
	}
	return o.writeHostLog(r, step, out)
}

func (o *runningOutputWorld) writeHostLog(r *domain.Run, step, out string) error {
	dir := filepath.Join(o.w.dir, ".cloche", "logs", r.TaskID, r.AttemptID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, step+".log"), []byte(out), 0o644)
}

func (o *runningOutputWorld) calledWorkflow(wf, step, out string) error {
	parent, err := o.begin(domain.RunStateRunning)
	if err != nil {
		return err
	}
	if err := o.capture(o.run, wf, false); err != nil {
		return err
	}
	child := domain.NewRun("r-child", wf)
	child.ProjectDir, child.TaskID, child.AttemptID = parent.ProjectDir, parent.TaskID, parent.AttemptID
	child.ParentRunID, child.ParentStepName = parent.ID, wf
	child.State, child.StartedAt = domain.RunStateRunning, parent.StartedAt
	if err := o.w.store.CreateRun(context.Background(), child); err != nil {
		return err
	}
	if err := o.w.store.UpdateRun(context.Background(), child); err != nil {
		return err
	}
	o.bc.Start(child.ID)
	if err := o.capture(child.ID, step, true); err != nil {
		return err
	}
	o.stream(child.ID, step, out)
	return nil
}

func (o *runningOutputWorld) inProgress(step, out string) error {
	if _, err := o.begin(domain.RunStateRunning); err != nil {
		return err
	}
	if err := o.capture(o.run, step, false); err != nil {
		return err
	}
	if out != "" {
		o.stream(o.run, step, out)
	}
	return nil
}

func (o *runningOutputWorld) finished(step, out string) error {
	r, err := o.begin(domain.RunStateFailed)
	if err != nil {
		return err
	}
	// seed already recorded the finished attempt's "test" step (result fail).
	if step != "test" {
		return fmt.Errorf("the finished attempt is seeded with a \"test\" step only")
	}
	return o.writeHostLog(r, step, out+"\n")
}

func (o *runningOutputWorld) open() error {
	o.detail = ""
	return o.w.openAttempt(len(o.w.runIDs))
}

var stepRowRe = regexp.MustCompile(`(?s)<a class="row run-step[^"]*" href="([^"]*)" data-step="([^"]*)"`)

// selectStep follows the step's row link, which selects the step without
// script. "wf/step" names a step of the called workflow row "wf".
func (o *runningOutputWorld) selectStep(name string) error {
	parent, leaf := "", name
	if i := strings.Index(name, "/"); i >= 0 {
		parent, leaf = name[:i], name[i+1:]
	}
	seenParent := parent == ""
	for _, m := range stepRowRe.FindAllStringSubmatch(o.w.page, -1) {
		if m[2] == parent {
			seenParent = true
			continue
		}
		if seenParent && m[2] == leaf {
			page, err := o.w.get(html.UnescapeString(m[1]))
			if err != nil {
				return err
			}
			o.w.page = page
			return o.readDetail(leaf)
		}
	}
	return fmt.Errorf("the run page has no row for step %q", name)
}

func (o *runningOutputWorld) readDetail(id string) error {
	re := regexp.MustCompile(`(?s)<section class="run-detail-pane[^"]*" data-step="` + regexp.QuoteMeta(id) + `"([^>]*)>.*?data-pane="output"(.*?)data-pane="log"`)
	m := re.FindStringSubmatch(o.w.page)
	if m == nil {
		return fmt.Errorf("no step detail for %q", id)
	}
	if strings.Contains(m[1], " hidden") {
		return fmt.Errorf("step detail for %q is not the selected one", id)
	}
	o.detail = m[2]
	return nil
}

// outputText is the text of the selected step's Output pane.
func (o *runningOutputWorld) outputText() (string, error) {
	if o.detail == "" {
		return "", fmt.Errorf("no step is selected")
	}
	t := regexp.MustCompile(`<[^>]*>`).ReplaceAllString(o.detail, " ")
	return html.UnescapeString(t), nil
}

func (o *runningOutputWorld) outputShows(want string) error {
	t, err := o.outputText()
	if err != nil {
		return err
	}
	if !strings.Contains(t, want) {
		return fmt.Errorf("step Output does not show %q: %s", want, strings.Join(strings.Fields(t), " "))
	}
	return nil
}

func initRunPageRunningOutputScenarios(ctx *godog.ScenarioContext) {
	o := &runningOutputWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if o.w != nil {
			o.w.close()
		}
		activeRunPage = nil
		*o = runningOutputWorld{}
		return c, nil
	})

	ctx.Step(`^a running attempt whose container step "([^"]*)" has completed with output "([^"]*)"$`, o.containerStep)
	ctx.Step(`^the user opens the run page of the running attempt$`, o.open)
	ctx.Step(`^the user selects the "([^"]*)" step on the run page$`, o.selectStep)
	ctx.Step(`^the step detail Output shows "([^"]*)"$`, o.outputShows)
	ctx.Step(`^a running attempt whose host step "([^"]*)" has completed with output "([^"]*)"$`, o.hostStep)
	ctx.Step(`^a running attempt whose called workflow "([^"]*)" has a completed step "([^"]*)" with output "([^"]*)"$`, o.calledWorkflow)
	ctx.Step(`^a running attempt whose step "([^"]*)" is in progress and has printed "([^"]*)"$`, o.inProgress)
	ctx.Step(`^the step detail Output is not blank$`, func() error {
		t, err := o.outputText()
		if err != nil {
			return err
		}
		if strings.TrimSpace(t) == "" {
			return fmt.Errorf("step Output is blank")
		}
		return nil
	})
	ctx.Step(`^the user has opened the run page of the running attempt$`, o.open)
	ctx.Step(`^the user reloads the run page$`, o.open)
	ctx.Step(`^the step prints "([^"]*)"$`, func(line string) error {
		o.stream(o.run, "test", line)
		return nil
	})
	ctx.Step(`^a running attempt whose step "([^"]*)" is in progress and has printed nothing$`, func(step string) error {
		return o.inProgress(step, "")
	})
	ctx.Step(`^the step detail Output says there is no output yet$`, func() error { return o.outputShows("No output yet") })
	ctx.Step(`^a finished attempt whose step "([^"]*)" failed with output "([^"]*)"$`, o.finished)
	ctx.Step(`^the user opens the run page of the finished attempt$`, o.open)
	ctx.Step(`^the maintainer reads docs/web\-dashboard\.md$`, func() error {
		b, err := os.ReadFile("../docs/web-dashboard.md")
		if err != nil {
			return err
		}
		o.detail = string(b)
		return nil
	})
	ctx.Step(`^it says that a running attempt shows completed steps' output in full and the step in progress as far as it has got$`, func() error {
		doc := strings.Join(strings.Fields(o.detail), " ")
		const want = "A running attempt shows completed steps' output in full and the step in progress as far as it has got"
		if !strings.Contains(doc, want) {
			return fmt.Errorf("docs/web-dashboard.md does not say %q", want)
		}
		return nil
	})
}
