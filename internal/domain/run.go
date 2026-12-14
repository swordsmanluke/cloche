package domain

import (
	"strings"
	"time"
)

type RunState string

const (
	RunStatePending   RunState = "pending"
	RunStateRunning   RunState = "running"
	RunStateWaiting   RunState = "waiting" // waiting at a poll step for external input
	RunStateSucceeded RunState = "succeeded"
	RunStateFailed    RunState = "failed"
	RunStateCancelled RunState = "cancelled"
	// RunStateParked marks runs that were explicitly quiesced (cloche loop quiesce) so they
	// are not failed at daemon restart and can be inspected or unparked by the operator.
	RunStateParked RunState = "parked"
)

// ActiveRunStates lists every RunState that IsActiveRunState reports as
// active: pending (not yet started), running, and waiting (parked at a poll
// step, driven asynchronously without holding a concurrency slot).
//
// RunStateParked is deliberately excluded: a parked run has been explicitly
// quiesced (by an operator via `cloche loop quiesce`, or by the daily budget cap)
// rather than progressing on its own, and already gets its own dedicated
// visibility in the console — the "parked" header pill/bucket.
// Folding it into "active" here would misrepresent a deliberately-paused run
// as in-progress. Callers that need to enumerate active states one at a time
// (e.g. querying a store which only filters by a single state) should
// iterate this slice rather than hand-rolling the list.
var ActiveRunStates = []RunState{RunStatePending, RunStateRunning, RunStateWaiting}

// IsActiveRunState reports whether state is one of ActiveRunStates — i.e.
// the run is still in progress rather than finished or explicitly parked.
// See ActiveRunStates for why RunStateParked is excluded.
func IsActiveRunState(state RunState) bool {
	for _, s := range ActiveRunStates {
		if s == state {
			return true
		}
	}
	return false
}

// RunListFilter holds optional filters for listing runs.
type RunListFilter struct {
	ProjectDir string
	State      RunState
	TaskID     string
	AttemptID  string
	Limit      int
	// Since, when set, restricts terminal-state runs to those completed at
	// or after this time; runs in an active state (pending/running/waiting/
	// parked) are always included regardless of Since/Before.
	Since time.Time
	// Before, when set, restricts terminal-state runs to those completed
	// strictly before this time. Combine with Since for a bounded window,
	// or use alone to page further into the past (e.g. task-stack cursor).
	Before time.Time
}

// StepInputKind classifies what a StepInput's Content is.
type StepInputKind string

const (
	StepInputPrompt StepInputKind = "prompt" // the rendered prompt an agent step was given
	StepInputScript StepInputKind = "script" // a script step's command and environment summary
	StepInputPoll   StepInputKind = "poll"   // a poll step's interval and condition
)

// StepInput is the exact input one execution of a step ran with, recorded
// just before the step starts so it can be inspected while the step is
// still running. Attempt counts executions of the same step within the run
// (a resumed or retried step gets a new attempt with its own input).
type StepInput struct {
	RunID     string
	StepName  string
	Attempt   int
	Kind      StepInputKind
	Content   string
	CreatedAt time.Time
}

type StepExecution struct {
	StepName    string
	Result      string
	Skipped     bool // true when the step's skip script bypassed execution
	StartedAt   time.Time
	CompletedAt time.Time
	Logs        string
	GitRef      string      // output state
	Usage       *TokenUsage // optional token usage for agent steps
}

func (e *StepExecution) Duration() time.Duration {
	return e.CompletedAt.Sub(e.StartedAt)
}

type Run struct {
	PK             int64 // internal DB primary key; zero for unsaved runs
	ID             string
	WorkflowName   string
	State          RunState
	ActiveSteps    []string
	StepExecutions []*StepExecution
	StartedAt      time.Time
	CompletedAt    time.Time
	ProjectDir     string
	ErrorMessage   string
	ContainerID    string
	BaseSHA        string // Git HEAD at run start, for result branch creation
	ContainerKept  bool   // true when the container was retained after run completion
	Title          string // One-line summary of the work being done
	IsHost         bool   // true for host workflow runs (vs container runs)
	ParentRunID    string // ID of the parent (host) run, empty for top-level runs
	ParentStepName string // Name of the parent step that spawned this child run, empty for top-level runs
	TaskID         string // optional task ID this run is associated with
	TaskTitle      string // title from the task tracker, for display after the task leaves the active snapshot
	AttemptID      string // ID of the attempt this run belongs to (v2)

	// Repository is the [[repositories]] name (RepositoryConfig.Name) this
	// run's workflow was scoped to, set at dispatch time from the resolved
	// workflow's single declared repo (see domain.SingleRepo). Empty for
	// legacy single-tree projects, workflows declaring zero or multiple
	// repos, and runs recorded before this field existed.
	Repository string

	// Repositories is the full set of RepositoryConfig.Name values this run
	// is attributed to, resolved by ResolveRunRepositories from Repository
	// plus richer signals (project_dir, touched repos, a multi-repo
	// workflow's declared list) that Repository alone can't capture. A run
	// may belong to more than one repository; nil/empty means unattributed
	// (shown only under the console's "all repos" tab). See
	// ResolveRunRepositories for the resolution order.
	Repositories []string

	// IsBuiltin is true when the workflow actually resolved for this run is a
	// built-in one (see internal/builtin), rather than parsed from a project's
	// .cloche files — even if a project workflow shares the built-in's name and
	// overrides it, in which case this stays false for that run.
	IsBuiltin bool
	// UserInitiated is true when this run was dispatched by an explicit request
	// (cloche run/resume) rather than by the orchestration loop or an automated trigger.
	UserInitiated bool

	// ParkedTitle says why a parked run is parked ("budget" for the daily
	// budget cap; empty for an operator quiesce). Survives daemon restart via
	// the runs table.
	ParkedTitle string
	// ParkedThreadID is legacy: older versions set it when a run parked on a
	// help thread. Nothing sets it now; the startup sweep
	// (sqlite.Store.FailThreadParkedRuns) fails any run still carrying one.
	ParkedThreadID string
}

// ParkedTitleBudget is the ParkedTitle of a run parked by the daily budget cap.
const ParkedTitleBudget = "budget"

// IsBudgetParked reports whether the run was parked by the budget cap.
func (r *Run) IsBudgetParked() bool {
	return r.State == RunStateParked && r.ParkedTitle == ParkedTitleBudget
}

func NewRun(id, workflowName string) *Run {
	return &Run{
		ID:           id,
		WorkflowName: workflowName,
		State:        RunStatePending,
	}
}

func (r *Run) Start() {
	r.State = RunStateRunning
	r.StartedAt = time.Now()
}

func (r *Run) RecordStepStart(stepName string) {
	r.ActiveSteps = append(r.ActiveSteps, stepName)
	r.StepExecutions = append(r.StepExecutions, &StepExecution{
		StepName:  stepName,
		StartedAt: time.Now(),
	})
}

func (r *Run) RecordStepComplete(stepName, result string) {
	// Remove from active steps
	for i, name := range r.ActiveSteps {
		if name == stepName {
			r.ActiveSteps = append(r.ActiveSteps[:i], r.ActiveSteps[i+1:]...)
			break
		}
	}
	// Mark execution complete
	for i := len(r.StepExecutions) - 1; i >= 0; i-- {
		if r.StepExecutions[i].StepName == stepName && r.StepExecutions[i].CompletedAt.IsZero() {
			r.StepExecutions[i].Result = result
			r.StepExecutions[i].CompletedAt = time.Now()
			return
		}
	}
}

// RecordStepSkipped marks a step as having been bypassed by its skip script.
// The wire is the result the skip script chose (used for routing), and Skipped
// is set to true so the status display can distinguish it from a normal completion.
func (r *Run) RecordStepSkipped(stepName, wire string) {
	for i, name := range r.ActiveSteps {
		if name == stepName {
			r.ActiveSteps = append(r.ActiveSteps[:i], r.ActiveSteps[i+1:]...)
			break
		}
	}
	for i := len(r.StepExecutions) - 1; i >= 0; i-- {
		if r.StepExecutions[i].StepName == stepName && r.StepExecutions[i].CompletedAt.IsZero() {
			r.StepExecutions[i].Result = wire
			r.StepExecutions[i].Skipped = true
			r.StepExecutions[i].CompletedAt = time.Now()
			return
		}
	}
}

// ActiveStepsString returns a comma-separated representation of active steps
// for backward-compatible serialization.
func (r *Run) ActiveStepsString() string {
	return strings.Join(r.ActiveSteps, ",")
}

// SetActiveStepsFromString parses a comma-separated string into ActiveSteps.
func (r *Run) SetActiveStepsFromString(s string) {
	if s == "" {
		r.ActiveSteps = nil
		return
	}
	r.ActiveSteps = strings.Split(s, ",")
}

// RepositoriesString returns a comma-separated representation of
// Repositories for storage, mirroring ActiveStepsString.
func (r *Run) RepositoriesString() string {
	return strings.Join(r.Repositories, ",")
}

// SetRepositoriesFromString parses a comma-separated string into
// Repositories, mirroring SetActiveStepsFromString.
func (r *Run) SetRepositoriesFromString(s string) {
	if s == "" {
		r.Repositories = nil
		return
	}
	r.Repositories = strings.Split(s, ",")
}

func (r *Run) Complete(state RunState) {
	r.State = state
	r.CompletedAt = time.Now()
}

// ShutdownCancelMessage is the ErrorMessage of a run the daemon's shutdown
// cancelled. The next daemon's startup sweep selects cancelled runs carrying
// it to release their loop task claims.
const ShutdownCancelMessage = "daemon shutting down"

// CancelForShutdown ends the run as cancelled by daemon shutdown, recording
// the marker the startup sweep looks for.
func (r *Run) CancelForShutdown() {
	r.Complete(RunStateCancelled)
	r.ErrorMessage = ShutdownCancelMessage
}

func (r *Run) Fail(msg string) {
	r.State = RunStateFailed
	r.CompletedAt = time.Now()
	r.ErrorMessage = msg
}

// FindFirstFailedStep returns the name of the first step that produced a
// failure result (fail/error) in the run's step executions.
// Returns empty string if no failed step is found.
func (r *Run) FindFirstFailedStep() string {
	for _, exec := range r.StepExecutions {
		if exec.Result == "fail" || exec.Result == "error" {
			return exec.StepName
		}
	}
	return ""
}

// FindParkedStep returns the name of the step that produced the reserved
// "parked" result, or "" if none is found. Used to resume a parked run from
// exactly the step that was suspended.
func (r *Run) FindParkedStep() string {
	for _, exec := range r.StepExecutions {
		if exec.Result == StepParked {
			return exec.StepName
		}
	}
	return ""
}

// stateSeverity returns a severity score for terminal RunStates.
// Higher values indicate worse outcomes.
func stateSeverity(s RunState) int {
	switch s {
	case RunStateSucceeded:
		return 0
	case RunStateCancelled:
		return 1
	case RunStateFailed:
		return 2
	default:
		return -1
	}
}

// WorseState returns the more severe of two terminal RunStates.
// Failed is worse than cancelled, which is worse than succeeded.
func WorseState(a, b RunState) RunState {
	if stateSeverity(b) > stateSeverity(a) {
		return b
	}
	return a
}

// latestByWorkflowName returns runs deduplicated by WorkflowName, keeping
// only the most recently started run per name. Runs without a WorkflowName
// are preserved as-is. This ensures that when a workflow is re-run (e.g.
// a finalize that was resumed after failure), only the latest run counts.
func latestByWorkflowName(runs []*Run) []*Run {
	latest := make(map[string]*Run, len(runs))
	var unnamed []*Run
	for _, r := range runs {
		if r.WorkflowName == "" {
			unnamed = append(unnamed, r)
			continue
		}
		if prev, ok := latest[r.WorkflowName]; !ok || r.StartedAt.After(prev.StartedAt) {
			latest[r.WorkflowName] = r
		}
	}
	result := make([]*Run, 0, len(latest)+len(unnamed))
	for _, r := range latest {
		result = append(result, r)
	}
	return append(result, unnamed...)
}

// AttemptAggregateStatus computes the aggregate status for runs within a single
// attempt. Active statuses (running, pending) outweigh terminal ones. Among
// terminal runs, the worst outcome wins: failed > cancelled > succeeded. This
// ensures that if any run in an attempt fails, the attempt is marked failed.
//
// When multiple runs share the same workflow name (e.g. a finalize run that was
// re-run after a failure), only the most recently started run is considered;
// earlier runs of the same workflow are superseded and do not affect the result.
func AttemptAggregateStatus(runs []*Run) RunState {
	if len(runs) == 0 {
		return RunStatePending
	}

	// Deduplicate: keep only the most recent run per workflow name so that
	// a successfully re-run finalize supersedes the earlier failed one.
	runs = latestByWorkflowName(runs)

	hasRunning := false
	hasWaiting := false
	hasPending := false
	hasParked := false
	for _, r := range runs {
		switch r.State {
		case RunStateRunning:
			hasRunning = true
		case RunStateWaiting:
			hasWaiting = true
		case RunStatePending:
			hasPending = true
		case RunStateParked:
			hasParked = true
		}
	}
	if hasRunning {
		return RunStateRunning
	}
	if hasWaiting {
		return RunStateWaiting
	}
	if hasParked {
		return RunStateParked
	}
	if hasPending {
		return RunStatePending
	}

	// All terminal: use worst state (failed > cancelled > succeeded).
	result := RunStateSucceeded
	for _, r := range runs {
		result = WorseState(result, r.State)
	}
	return result
}

// TaskAggregateStatus computes the aggregate status for a group of runs
// representing attempts at a task. Active statuses (running, pending) outweigh
// terminal ones. Among terminal runs, host runs (which represent the full
// attempt including finalize) take precedence over child container runs.
// If no host runs exist, the most recently started run determines the result.
func TaskAggregateStatus(runs []*Run) RunState {
	if len(runs) == 0 {
		return RunStatePending
	}

	// Active statuses outweigh terminal ones. Prefer running > waiting > pending.
	hasRunning := false
	hasWaiting := false
	hasPending := false
	hasParked := false
	for _, r := range runs {
		switch r.State {
		case RunStateRunning:
			hasRunning = true
		case RunStateWaiting:
			hasWaiting = true
		case RunStatePending:
			hasPending = true
		case RunStateParked:
			hasParked = true
		}
	}
	if hasRunning {
		return RunStateRunning
	}
	if hasWaiting {
		return RunStateWaiting
	}
	if hasParked {
		return RunStateParked
	}
	if hasPending {
		return RunStatePending
	}

	// All runs are terminal. Prefer the most recently started host run,
	// since it reflects the full attempt outcome (including finalize).
	// Child container runs start after their parent, so naive most-recent
	// selection would incorrectly pick a succeeded child over a failed host.
	var latestHost *Run
	var latest *Run
	for _, r := range runs {
		if r.IsHost && (latestHost == nil || r.StartedAt.After(latestHost.StartedAt)) {
			latestHost = r
		}
		if latest == nil || r.StartedAt.After(latest.StartedAt) {
			latest = r
		}
	}
	if latestHost != nil {
		return latestHost.State
	}
	return latest.State
}
