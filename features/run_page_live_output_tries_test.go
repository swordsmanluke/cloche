package features_test

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/logstream"
)

// Step definitions for run_page_live_output_tries.feature. They reuse the
// running-output world: a real store and broadcaster seeded the way the
// daemon fills them, the real handler, and the step detail the page renders.

type liveTriesWorld struct {
	runningOutputWorld
	selectID string   // row to select ("wf/step" for a called workflow's step)
	texts    []string // Output text of each repeated page open
}

func (t *liveTriesWorld) started(runID, step string) {
	t.bc.Publish(runID, logstream.LogLine{Timestamp: time.Now().Format(time.RFC3339), Type: "status",
		Content: "step_started: " + step, StepName: step, RunID: runID})
}

func (t *liveTriesWorld) hostAndCalled(step, hostLine, ownLine string) error {
	if err := t.calledWorkflow("called", step, ""); err != nil {
		return err
	}
	// calledWorkflow streams an empty line for the child; add the real ones.
	t.stream(t.run, step, hostLine)
	t.stream("r-child", step, ownLine)
	t.selectID = "called/" + step
	return nil
}

func (t *liveTriesWorld) retried(step, one, two string) error {
	if _, err := t.begin(domain.RunStateRunning); err != nil {
		return err
	}
	ctx := context.Background()
	at := time.Date(2026, 11, 19, 9, 1, 0, 0, time.UTC)
	if err := t.w.store.SaveCapture(ctx, t.run, &domain.StepExecution{StepName: step, StartedAt: at}); err != nil {
		return err
	}
	if err := t.w.store.SaveCapture(ctx, t.run, &domain.StepExecution{StepName: step, Result: "fail", StartedAt: at, CompletedAt: at.Add(time.Minute)}); err != nil {
		return err
	}
	if err := t.capture(t.run, step, false); err != nil {
		return err
	}
	t.started(t.run, step)
	t.stream(t.run, step, one)
	t.started(t.run, step)
	t.stream(t.run, step, two)
	return nil
}

func (t *liveTriesWorld) selectTry(n int, step string) error {
	if err := t.open(); err != nil {
		return err
	}
	return t.selectStep(fmt.Sprintf("%s-%d", step, n))
}

func (t *liveTriesWorld) notShow(s string) error {
	text, err := t.outputText()
	if err != nil {
		return err
	}
	if strings.Contains(text, s) {
		return fmt.Errorf("step Output shows %q: %s", s, strings.Join(strings.Fields(text), " "))
	}
	return nil
}

func before(text, a, b string) error {
	i, j := strings.Index(text, a), strings.Index(text, b)
	if i < 0 || j < 0 || i > j {
		return fmt.Errorf("want %q before %q in: %s", a, b, strings.Join(strings.Fields(text), " "))
	}
	return nil
}
