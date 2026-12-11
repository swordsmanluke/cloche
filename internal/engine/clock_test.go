package engine_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
)

const clockLimit = 300 * time.Millisecond

// fakePollExecutor stands in for the daemon and host executors: a workflow_name
// step runs the "called" workflow, a poll step pauses the enclosing clocks and
// sleeps instead of running a poll script, and a script step just sleeps.
type fakePollExecutor struct {
	called *domain.Workflow
	sleep  map[string]time.Duration // per step name
	// callErr receives the calling step's ctx.Err() once the call returns.
	callErr error
}

func (f *fakePollExecutor) Execute(ctx context.Context, step *domain.Step) (domain.StepResult, error) {
	if step.Type == domain.StepTypeWorkflow {
		run, err := engine.New(f).Run(ctx, f.called)
		f.callErr = ctx.Err()
		if f.callErr == context.DeadlineExceeded {
			return domain.StepResult{Result: "timeout"}, nil
		}
		if err != nil || run.State != domain.RunStateSucceeded {
			return domain.StepResult{Result: "fail"}, nil
		}
		return domain.StepResult{Result: "success"}, nil
	}
	if step.Type == domain.StepTypePoll {
		defer engine.PauseClocks(ctx)()
	}
	select {
	case <-time.After(f.sleep[step.Name]):
		return domain.StepResult{Result: "success"}, nil
	case <-ctx.Done():
		return domain.StepResult{Result: "timeout"}, nil
	}
}

// calledWorkflow runs the named steps in order; "wait*" ones are poll steps.
func calledWorkflow(names ...string) *domain.Workflow {
	wf := &domain.Workflow{Name: "called", Steps: map[string]*domain.Step{}, EntryStep: names[0]}
	for i, name := range names {
		typ := domain.StepTypeScript
		if len(name) >= 4 && name[:4] == "wait" {
			typ = domain.StepTypePoll
		}
		wf.Steps[name] = &domain.Step{Name: name, Type: typ, Results: []string{"success", "timeout"}, Config: map[string]string{}}
		next := domain.StepDone
		if i+1 < len(names) {
			next = names[i+1]
		}
		wf.Wiring = append(wf.Wiring,
			domain.Wire{From: name, Result: "success", To: next},
			domain.Wire{From: name, Result: "timeout", To: domain.StepAbort})
	}
	return wf
}

// runCall calls wf from a step limited to clockLimit and returns its result.
func runCall(t *testing.T, ctx context.Context, f *fakePollExecutor) (string, *domain.Run, error) {
	t.Helper()
	caller := &domain.Workflow{
		Name: "caller",
		Steps: map[string]*domain.Step{"call": {
			Name: "call", Type: domain.StepTypeWorkflow, Results: []string{"success", "fail", "timeout"},
			Config: map[string]string{"workflow_name": "called", "timeout": clockLimit.String()},
		}},
		Wiring: []domain.Wire{
			{From: "call", Result: "success", To: domain.StepDone},
			{From: "call", Result: "fail", To: domain.StepAbort},
			{From: "call", Result: "timeout", To: domain.StepAbort},
		},
		EntryStep: "call",
	}
	run, err := engine.New(f).Run(ctx, caller)
	require.NotNil(t, run)
	require.Len(t, run.StepExecutions, 1)
	return run.StepExecutions[0].Result, run, err
}

func TestStepClock_PollWaitDoesNotCount(t *testing.T) {
	f := &fakePollExecutor{
		called: calledWorkflow("before", "wait", "after"),
		sleep:  map[string]time.Duration{"before": clockLimit / 6, "wait": 2 * clockLimit, "after": clockLimit / 6},
	}
	result, _, err := runCall(t, context.Background(), f)
	require.NoError(t, err)
	assert.Equal(t, "success", result)
}

func TestStepClock_WorkAroundAWaitAddsUp(t *testing.T) {
	f := &fakePollExecutor{
		called: calledWorkflow("before", "wait", "after"),
		sleep: map[string]time.Duration{
			"before": clockLimit * 2 / 3, "wait": clockLimit, "after": clockLimit * 2 / 3,
		},
	}
	result, _, _ := runCall(t, context.Background(), f)
	assert.Equal(t, "timeout", result)
	assert.Equal(t, context.DeadlineExceeded, f.callErr)
}

func TestStepClock_ParallelWorkKeepsCounting(t *testing.T) {
	called := calledWorkflow("start", "wait")
	called.Steps["slow"] = &domain.Step{Name: "slow", Type: domain.StepTypeScript, Results: []string{"success", "timeout"}, Config: map[string]string{}}
	called.Wiring = append(called.Wiring,
		domain.Wire{From: "start", Result: "success", To: "slow"},
		domain.Wire{From: "slow", Result: "success", To: domain.StepDone},
		domain.Wire{From: "slow", Result: "timeout", To: domain.StepAbort})
	f := &fakePollExecutor{called: called, sleep: map[string]time.Duration{"wait": time.Minute, "slow": time.Minute}}

	start := time.Now()
	result, _, _ := runCall(t, context.Background(), f)
	assert.Equal(t, "timeout", result)
	assert.Less(t, time.Since(start), 10*clockLimit)
}

func TestStepClock_PollStepKeepsItsOwnTimeout(t *testing.T) {
	called := calledWorkflow("wait")
	called.Steps["wait"].Config["timeout"] = (2 * clockLimit).String()
	f := &fakePollExecutor{called: called, sleep: map[string]time.Duration{"wait": time.Minute}}

	start := time.Now()
	result, _, _ := runCall(t, context.Background(), f)
	assert.Equal(t, "fail", result, "the called workflow aborts on the poll's timeout; the caller did not time out")
	assert.GreaterOrEqual(t, time.Since(start), 2*clockLimit)
	assert.NoError(t, f.callErr)
}

func TestStepClock_CancelDuringWait(t *testing.T) {
	f := &fakePollExecutor{called: calledWorkflow("wait"), sleep: map[string]time.Duration{"wait": time.Minute}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(2*clockLimit, cancel)

	start := time.Now()
	_, run, err := runCall(t, ctx, f)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, domain.RunStateCancelled, run.State)
	assert.Equal(t, context.Canceled, f.callErr)
	assert.Less(t, time.Since(start), 10*clockLimit)
}
