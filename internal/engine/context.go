package engine

import (
	"context"

	"github.com/swordsmanluke/cloche/internal/domain"
)

type contextKey int

const (
	stepTriggerKey contextKey = iota
	workflowKey
	shutdownKey
	callPathKey
	clockKey
)

// WithCall returns ctx for the steps of a workflow called by the step named
// step: their call path is the caller's plus step.
func WithCall(ctx context.Context, step string) context.Context {
	return withCallPath(ctx, append(append([]string(nil), CallPath(ctx)...), step))
}

func withCallPath(ctx context.Context, path []string) context.Context {
	return context.WithValue(ctx, callPathKey, path)
}

// CallPath lists the calling steps that led to the running workflow, outermost
// first; empty for a run's own steps. The caller must not modify it.
func CallPath(ctx context.Context) []string {
	path, _ := ctx.Value(callPathKey).([]string)
	return path
}

// CarryCallPath copies from's call path onto ctx, for work that must outlive
// from but still belongs to the same call.
func CarryCallPath(ctx, from context.Context) context.Context {
	if path := CallPath(from); len(path) > 0 {
		return withCallPath(ctx, path)
	}
	return ctx
}

// StepID is the identity of the step named name in the running workflow (see
// domain.CallPathSep).
func StepID(ctx context.Context, name string) string {
	return domain.QualifiedStepName(CallPath(ctx), name)
}

// WithShutdownSignal attaches the daemon's shutdown signal to ctx. Once done
// is closed, an engine running under ctx (or under any step context derived
// from it, e.g. a sub-workflow) stops dispatching: it launches no further
// step — not even fail-branch cleanup such as unclaim, since the daemon those
// steps call back into is going away — waits for the steps already running
// to return, and ends the run as cancelled. Contrast plain ctx cancellation
// (cloche stop), which walks fail wires so cleanup steps still run.
func WithShutdownSignal(ctx context.Context, done <-chan struct{}) context.Context {
	return context.WithValue(ctx, shutdownKey, done)
}

// shutdownSignal returns the channel attached by WithShutdownSignal, or nil
// (which never fires in a select) when there is none.
func shutdownSignal(ctx context.Context) <-chan struct{} {
	ch, _ := ctx.Value(shutdownKey).(<-chan struct{})
	return ch
}

// StepTrigger carries information about the step and result that triggered
// the current step to run.
type StepTrigger struct {
	PrevStep   string
	PrevResult string
}

// WithStepTrigger returns a new context with the given StepTrigger attached.
func WithStepTrigger(ctx context.Context, t StepTrigger) context.Context {
	return context.WithValue(ctx, stepTriggerKey, t)
}

// GetStepTrigger retrieves the StepTrigger from the context, if present.
func GetStepTrigger(ctx context.Context) (StepTrigger, bool) {
	t, ok := ctx.Value(stepTriggerKey).(StepTrigger)
	return t, ok
}

// WithWorkflow returns a new context with the given Workflow attached.
// The engine sets this before calling StepExecutor.Execute so that executors
// can inspect the workflow location and configuration.
func WithWorkflow(ctx context.Context, wf *domain.Workflow) context.Context {
	return context.WithValue(ctx, workflowKey, wf)
}

// WorkflowFromContext retrieves the Workflow from the context, if present.
func WorkflowFromContext(ctx context.Context) (*domain.Workflow, bool) {
	wf, ok := ctx.Value(workflowKey).(*domain.Workflow)
	return wf, ok
}
