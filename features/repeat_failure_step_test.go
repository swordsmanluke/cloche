package features_test

import (
	"context"
	"fmt"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initRepeatFailureStepScenarios) }

// repeatFailCtx builds a failed top-level run with a chain of descendant runs
// and reads the failing step back from attention.TaskFailureStreak, the source
// of the repeat-failure signal's step (an empty step is rendered "unknown").
type repeatFailCtx struct {
	runs   []*domain.Run
	streak attention.FailureStreak
}

func (c *repeatFailCtx) failedRun(id, parent string, steps ...*domain.StepExecution) *domain.Run {
	r := &domain.Run{ID: id, TaskID: "T-1", ParentRunID: parent, WorkflowName: "wf-" + id,
		State: domain.RunStateFailed, StartedAt: time.Now().Add(-time.Hour), StepExecutions: steps}
	if parent == "" {
		r.IsHost = true
		r.ErrorMessage = "boom"
	}
	c.runs = append(c.runs, r)
	return r
}

func stepExec(name, result string) *domain.StepExecution {
	return &domain.StepExecution{StepName: name, Result: result}
}

// nested builds top -> (depth-1 failing-free descendants) -> a run failing at step.
func (c *repeatFailCtx) nested(depth int, step string) {
	c.failedRun("top", "")
	parent := "top"
	for d := 1; d < depth; d++ {
		id := fmt.Sprintf("d%d", d)
		c.failedRun(id, parent)
		parent = id
	}
	c.failedRun("leaf", parent, stepExec("setup", "success"), stepExec(step, "fail"))
}

func initRepeatFailureStepScenarios(ctx *godog.ScenarioContext) {
	c := &repeatFailCtx{}
	ctx.Before(func(cx context.Context, _ *godog.Scenario) (context.Context, error) {
		*c = repeatFailCtx{}
		return cx, nil
	})
	ctx.Step(`^a top-level run whose child run failed at step "([^"]*)"$`, func(s string) error { c.nested(1, s); return nil })
	ctx.Step(`^a top-level run whose grandchild run failed at step "([^"]*)"$`, func(s string) error { c.nested(2, s); return nil })
	ctx.Step(`^a top-level run whose great-grandchild run failed at step "([^"]*)"$`, func(s string) error { c.nested(3, s); return nil })
	ctx.Step(`^a top-level run with no failed descendant runs$`, func() error {
		c.failedRun("top", "")
		c.failedRun("child", "top")
		return nil
	})
	ctx.Step(`^a top-level run with a succeeded child run and a grandchild run failed at step "([^"]*)"$`, func(s string) error {
		c.failedRun("top", "")
		ok := c.failedRun("child", "top", stepExec("build", "success"))
		ok.State = domain.RunStateSucceeded
		c.failedRun("grand", "child", stepExec(s, "fail"))
		return nil
	})
	ctx.Step(`^the repeat-failure signal is produced$`, func() error {
		c.streak = attention.TaskFailureStreak(c.runs, "T-1")
		return nil
	})
	ctx.Step(`^the signal names the failing step "([^"]*)"$`, func(s string) error {
		if c.streak.FailedStep != s {
			return fmt.Errorf("failing step = %q, want %q", c.streak.FailedStep, s)
		}
		return nil
	})
	ctx.Step(`^the signal reports the failing step as unknown$`, func() error {
		if c.streak.FailedStep != "" {
			return fmt.Errorf("failing step = %q, want empty (unknown)", c.streak.FailedStep)
		}
		return nil
	})
	ctx.Step(`^the signal is still produced$`, func() error {
		if c.streak.Count < 1 || c.streak.LatestRunID != "top" {
			return fmt.Errorf("no failure streak: %+v", c.streak)
		}
		return nil
	})
}
