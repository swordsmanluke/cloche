package host

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/activitylog"
	"github.com/swordsmanluke/cloche/internal/adapters/agents/prompt"
	"github.com/swordsmanluke/cloche/internal/builtin"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/logstream"
	"github.com/swordsmanluke/cloche/internal/module"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Ensure hostStatusHandler implements engine.StatusHandler.
var _ engine.StatusHandler = (*hostStatusHandler)(nil)

// Runner executes a host workflow by parsing host.cloche and walking the step graph.
type Runner struct {
	Store        ports.RunStore
	Captures     ports.CaptureStore     // optional: saves step captures for cloche logs
	LogBroadcast *logstream.Broadcaster // optional: publishes live log lines
	ActivityLog  *activitylog.Logger    // optional: records step events to .cloche/activity.log
	Executor     engine.StepExecutor    // optional: custom executor (e.g. DaemonExecutor); when nil, a default host.Executor is created
	PollCoord    *PollCoordinator       // optional: coordinator for loop-driven poll step polling
	TaskID       string                 // optional task ID assigned by the daemon loop
	TaskTitle    string                 // optional task title for display in the web UI
	AttemptID    string                 // optional attempt ID for v2 tracking
	ParentRunID  string                 // optional parent run ID (links this run to another in the UI)
	ExtraEnv     []string               // additional KEY=VALUE env vars passed to all steps
	// KVTaskID/KVAttemptID give an ephemeral run (no TaskID, e.g. list-tasks)
	// a KV namespace, so its scripts can `clo set` contract outputs.
	KVTaskID      string
	KVAttemptID   string
	SkipRunRecord bool // when true, don't persist a run record to the store
	KeepContext   bool // when true, don't delete the attempt's KV on success (claim-task: its outputs are read after the run)
	UserInitiated bool // true when dispatched by an explicit user request rather than an automated trigger (see domain.Run.UserInitiated)
	// SubRepo is the [[repositories]] name matched when projectDir was
	// itself resolved from a sub-repo path (see
	// grpc.ClocheServer.foldSubRepoProjectDir), attributed to the run via
	// rule (b) of domain.ResolveRunRepositories. Empty for ordinary
	// project-root dispatches.
	SubRepo string
}

// containerCleaner is implemented by executors that manage container lifecycle
// (e.g. DaemonExecutor). The Runner calls Close after the workflow completes
// to stop and optionally remove containers.
type containerCleaner interface {
	Close(succeeded bool)
}

// RunResult contains the outcome of a host workflow execution.
type RunResult struct {
	RunID        string
	State        domain.RunState
	OutputDir    string // path to the step output directory
	FailedStep   string // first step that returned fail/error, "" if none
	tmpOutputDir string // non-empty if OutputDir is a temp dir that callers should clean up
}

// Run parses .cloche/host.cloche from projectDir and executes the "main" workflow.
func (r *Runner) Run(ctx context.Context, projectDir string) (*RunResult, error) {
	return r.RunWithID(ctx, projectDir, domain.GenerateRunID("main", r.AttemptID))
}

// RunWithID is like Run but uses the provided run ID instead of generating one.
func (r *Runner) RunWithID(ctx context.Context, projectDir string, orchRunID string) (*RunResult, error) {
	return r.runNamedWorkflow(ctx, projectDir, "main", orchRunID)
}

// RunNamed executes a named host workflow, generating a new run ID.
func (r *Runner) RunNamed(ctx context.Context, projectDir string, workflowName string) (*RunResult, error) {
	orchRunID := domain.GenerateRunID(workflowName, r.AttemptID)
	return r.runNamedWorkflow(ctx, projectDir, workflowName, orchRunID)
}

// RunNamedWithID executes a named host workflow using the provided run ID.
func (r *Runner) RunNamedWithID(ctx context.Context, projectDir string, workflowName string, runID string) (*RunResult, error) {
	return r.runNamedWorkflow(ctx, projectDir, workflowName, runID)
}

// runNamedWorkflow is the internal implementation that runs a specific named
// host workflow. Searches all .cloche files for the workflow.
func (r *Runner) runNamedWorkflow(ctx context.Context, projectDir string, workflowName string, orchRunID string) (*RunResult, error) {
	wf, err := findHostWorkflow(projectDir, workflowName)
	if err != nil {
		return nil, err
	}
	return r.runWorkflow(withRootEnv(ctx, projectDir, workflowName), projectDir, wf, orchRunID)
}

// RunWorkflowDef executes an already-resolved host workflow (e.g. one a bind
// resolved to a module export) using the provided run ID.
func (r *Runner) RunWorkflowDef(ctx context.Context, projectDir string, wf *domain.Workflow, runID string) (*RunResult, error) {
	return r.runWorkflow(ctx, projectDir, wf, runID)
}

// attemptRepos returns the repos attemptID selected, or nil when it selected
// none or has no record.
func (r *Runner) attemptRepos(ctx context.Context, attemptID string) []string {
	if r.Store == nil || attemptID == "" {
		return nil
	}
	attempt, err := r.Store.GetAttempt(ctx, attemptID)
	if err != nil || attempt == nil {
		return nil
	}
	return attempt.Repos
}

// runWorkflow is the shared implementation behind runNamedWorkflow and
// RunWorkflowDef.
func (r *Runner) runWorkflow(ctx context.Context, projectDir string, wf *domain.Workflow, orchRunID string) (*RunResult, error) {

	attemptRepos := r.attemptRepos(ctx, r.AttemptID)

	// Create output directory for step outputs.
	// v2 runs use .cloche/logs/<taskID>/<attemptID>/; ephemeral runs
	// without a task ID (e.g. list-tasks) use a temp directory to avoid
	// leaving v1-style dirs in the project.
	var outputDir string
	var tmpOutputDir string
	if r.TaskID != "" {
		attemptID := r.AttemptID
		if attemptID == "" {
			attemptID = domain.GenerateAttemptID()
		}
		outputDir = filepath.Join(projectDir, ".cloche", "logs", r.TaskID, attemptID)
	} else {
		dir, err := os.MkdirTemp("", "cloche-run-*")
		if err != nil {
			return nil, fmt.Errorf("creating temp output dir: %w", err)
		}
		outputDir = dir
		tmpOutputDir = dir
	}
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return nil, fmt.Errorf("creating output dir: %w", err)
	}

	log.Printf("host workflow: starting %q for project %s (run %s)", wf.Name, projectDir, orchRunID)

	// Persist the host run in the store so it appears in list/status/logs.
	// When SkipRunRecord is set (e.g. for list-tasks polling), skip creating
	// the record to avoid cluttering the run history.
	if !r.SkipRunRecord {
		hostRun := domain.NewRun(orchRunID, wf.Name)
		hostRun.ProjectDir = projectDir
		hostRun.IsHost = true
		hostRun.TaskID = r.TaskID
		hostRun.TaskTitle = r.TaskTitle
		hostRun.AttemptID = r.AttemptID
		hostRun.ParentRunID = r.ParentRunID
		hostRun.IsBuiltin = wf.Builtin
		hostRun.UserInitiated = r.UserInitiated
		selected := config.RepositoryNamesFor(projectDir, attemptRepos)
		hostRun.Repository = domain.SingleRepo(selected)
		hostRun.Repositories = domain.ResolveRunRepositories(hostRun.Repository, r.SubRepo, nil, selected)
		if err := r.Store.CreateRun(ctx, hostRun); err != nil {
			return nil, fmt.Errorf("creating host run record: %w", err)
		}
		hostRun.Start()
		_ = r.Store.UpdateRun(ctx, hostRun)

		// Persist ExtraEnv so resume can restore it.
		saveExtraEnv(ctx, r.Store, r.TaskID, r.AttemptID, orchRunID, r.ExtraEnv)
	}

	hostExec := &Executor{
		ProjectDir:   projectDir,
		MainDir:      MainWorktreeDir(projectDir),
		Store:        r.Store,
		PollStore:    pollStoreOf(r.Store),
		PollCoord:    r.PollCoord,
		OutputDir:    outputDir,
		Wires:        wf.Wiring,
		HostRunID:    orchRunID,
		TaskID:       firstNonEmpty(r.TaskID, r.KVTaskID),
		AttemptID:    firstNonEmpty(r.AttemptID, r.KVAttemptID),
		WorkflowName: wf.Name,
		Silent:       r.SkipRunRecord,
		ExtraEnv:     r.ExtraEnv,
	}

	// Configure agent from workflow-level host config
	if cmd := wf.Config["host.agent_command"]; cmd != "" {
		hostExec.AgentCommands = prompt.ParseCommands(cmd)
	}
	if args := wf.Config["host.agent_args"]; args != "" {
		hostExec.AgentArgs = strings.Fields(args)
	}

	// Use the custom executor if provided (e.g. DaemonExecutor for workflow_name
	// step routing), otherwise fall back to the plain host executor.
	var stepExec engine.StepExecutor = hostExec
	if r.Executor != nil {
		// Give the composite executor the fully-configured host executor so it
		// can delegate script/agent steps with correct OutputDir, Wires, etc.
		if cfg, ok := r.Executor.(engine.HostExecutorConfigurer); ok {
			cfg.SetHostExecutor(hostExec)
		}
		stepExec = r.Executor
	}

	// Create a logstream.Writer so host runs persist logs to full.log,
	// matching container-side behavior where the agent writes full.log.
	// Silent runs (SkipRunRecord) also write it: it lands in the ephemeral
	// output dir and is only kept if the run fails (persistSilentFailure).
	var ulog *logstream.Writer
	{
		w, err := logstream.NewAtDir(outputDir)
		if err != nil {
			log.Printf("host workflow [%s]: failed to create log writer: %v", orchRunID, err)
		} else {
			ulog = w
		}
	}

	// Register run in broadcaster so IsActive returns true for live-stream callers.
	if r.LogBroadcast != nil {
		r.LogBroadcast.Start(orchRunID)
	}

	// A silent run writes no step captures or activity entries as it goes;
	// a failure is persisted afterwards (persistSilentFailure).
	captures, activityLog := r.Captures, r.ActivityLog
	if r.SkipRunRecord {
		captures, activityLog = nil, nil
	}
	eng := engine.New(stepExec)
	eng.SetStatusHandler(&hostStatusHandler{
		projectDir:   projectDir,
		orchRunID:    orchRunID,
		store:        r.Store,
		captures:     captures,
		logBroadcast: r.LogBroadcast,
		outputDir:    outputDir,
		logWriter:    ulog,
		activityLog:  activityLog,
		taskID:       r.TaskID,
		attemptID:    r.AttemptID,
		workflowName: wf.Name,
	})

	run, runErr := eng.Run(ctx, wf)

	if ulog != nil {
		ulog.Close()
	}

	result := &RunResult{
		RunID:        orchRunID,
		State:        domain.RunStateFailed,
		OutputDir:    outputDir,
		tmpOutputDir: tmpOutputDir,
	}
	if run != nil {
		result.State = run.State
		result.FailedStep = run.FindFirstFailedStep()
	}

	// Clean up containers held by the executor (e.g. pool sessions from
	// container sub-workflows dispatched by the DaemonExecutor).
	if cc, ok := stepExec.(containerCleaner); ok {
		cc.Close(result.State == domain.RunStateSucceeded)
	}

	// Persist final state. Use context.Background() because ctx may have been
	// cancelled if the run was stopped externally (cloche stop). Skip
	// overwriting a Cancelled state set by StopRun.
	if !r.SkipRunRecord {
		cleanupCtx := context.Background()
		hostRun, _ := r.Store.GetRun(cleanupCtx, orchRunID)
		if hostRun != nil {
			recordHostRunOutcome(hostRun, runErr, result.State, func() string { return r.describeFailure(ctx, run, orchRunID) })
			hostRun.ActiveSteps = nil
			_ = r.Store.UpdateRun(cleanupCtx, hostRun)
		}
	}

	// A silent run that failed must stay visible: persist it after the fact.
	if r.SkipRunRecord && (runErr != nil || result.State != domain.RunStateSucceeded) {
		r.persistSilentFailure(ctx, projectDir, wf, orchRunID, run, runErr, outputDir, attemptRepos, hostExec.SilentInputs())
	}

	// Signal live-stream subscribers that this run is done (after state update
	// so subscribers see the final state when their channel closes).
	if r.LogBroadcast != nil {
		r.LogBroadcast.Finish(orchRunID)
	}

	if runErr != nil {
		log.Printf("host workflow: %q failed for %s: %v", wf.Name, projectDir, runErr)
		return result, runErr
	}

	// Clean up ephemeral runtime state on success.
	// On failure, keep it so resume can restore ExtraEnv and context.
	if r.TaskID != "" && !r.KeepContext && result.State == domain.RunStateSucceeded {
		cleanupRunContext(context.Background(), r.Store, projectDir, r.TaskID, r.AttemptID)
	}

	log.Printf("host workflow: %q completed for %s with state %s", wf.Name, projectDir, run.State)
	return result, nil
}

// pollStoreOf returns store as a PollStore, or nil when it keeps no polls.
func pollStoreOf(store ports.RunStore) ports.PollStore {
	polls, _ := store.(ports.PollStore)
	return polls
}

// persistSilentFailure records a failed silent run (SkipRunRecord) that left
// no store rows while it ran: the run, its step executions and its logs, so
// the failure is as visible as any other host run. Successful silent runs
// never reach here and leave nothing behind.
func (r *Runner) persistSilentFailure(ctx context.Context, projectDir string, wf *domain.Workflow, runID string, run *domain.Run, runErr error, outputDir string, attemptRepos []string, inputs []*domain.StepInput) {
	if r.Store == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)

	// Keep the logs where the log readers look for a run with no task/attempt.
	logDir := outputDir
	if r.TaskID == "" || r.AttemptID == "" {
		logDir = filepath.Join(projectDir, ".cloche", runID, "output")
		if err := copyDirFiles(outputDir, logDir); err != nil {
			log.Printf("host workflow [%s]: keeping logs of failed silent run: %v", runID, err)
		}
	}

	hostRun := domain.NewRun(runID, wf.Name)
	hostRun.ProjectDir = projectDir
	hostRun.IsHost = true
	hostRun.TaskID = r.TaskID
	hostRun.TaskTitle = r.TaskTitle
	hostRun.AttemptID = r.AttemptID
	hostRun.ParentRunID = r.ParentRunID
	hostRun.IsBuiltin = wf.Builtin
	hostRun.UserInitiated = r.UserInitiated
	selected := config.RepositoryNamesFor(projectDir, attemptRepos)
	hostRun.Repository = domain.SingleRepo(selected)
	hostRun.Repositories = domain.ResolveRunRepositories(hostRun.Repository, r.SubRepo, nil, selected)
	if err := r.Store.CreateRun(ctx, hostRun); err != nil {
		log.Printf("host workflow [%s]: persisting failed silent run: %v", runID, err)
		return
	}
	hostRun.Start()
	if runErr != nil {
		hostRun.Fail(runErr.Error())
	} else {
		hostRun.Fail(r.describeFailure(ctx, run, runID))
	}
	hostRun.ActiveSteps = nil
	_ = r.Store.UpdateRun(ctx, hostRun)

	if sis, ok := r.Store.(ports.StepInputStore); ok {
		for _, in := range inputs {
			_ = sis.SaveStepInput(ctx, in)
		}
	}

	caps := r.Captures
	if caps == nil {
		caps, _ = r.Store.(ports.CaptureStore)
	}
	if caps == nil || run == nil {
		return
	}
	for _, se := range run.StepExecutions {
		_ = caps.SaveCapture(ctx, runID, &domain.StepExecution{StepName: se.StepName, StartedAt: se.StartedAt})
		if !se.CompletedAt.IsZero() {
			_ = caps.SaveCapture(ctx, runID, &domain.StepExecution{
				StepName: se.StepName, Result: se.Result, Skipped: se.Skipped,
				CompletedAt: se.CompletedAt, Usage: se.Usage,
			})
		}
	}
}

// copyDirFiles copies the regular files directly inside src into dst.
func copyDirFiles(src, dst string) error {
	if err := os.MkdirAll(dst, 0755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), data, 0644); err != nil {
			return err
		}
	}
	return nil
}

// ResumeRun resumes a failed host workflow run from a specific step.
// Steps before resumeFrom are replayed from their stored results.
func (r *Runner) ResumeRun(ctx context.Context, run *domain.Run, resumeFrom string) (*RunResult, error) {
	wf, err := findHostWorkflow(run.ProjectDir, run.WorkflowName)
	if err != nil {
		return nil, err
	}

	// Validate the resume step exists
	if _, ok := wf.Steps[resumeFrom]; !ok {
		return nil, fmt.Errorf("step %q not found in workflow %q", resumeFrom, run.WorkflowName)
	}
	ctx = withRootEnv(ctx, run.ProjectDir, run.WorkflowName)

	// Use v2 log paths when task/attempt IDs are available, matching the
	// normal run path. Fall back to legacy .cloche/<runID>/output/ otherwise.
	var outputDir string
	if run.TaskID != "" && run.AttemptID != "" {
		outputDir = filepath.Join(run.ProjectDir, ".cloche", "logs", run.TaskID, run.AttemptID)
	} else {
		outputDir = filepath.Join(run.ProjectDir, ".cloche", run.ID, "output")
	}
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return nil, fmt.Errorf("creating output dir: %w", err)
	}

	log.Printf("host workflow: resuming %q from step %q for project %s (run %s)", wf.Name, resumeFrom, run.ProjectDir, run.ID)

	// Restore child_run_id from the DB if the context store was cleaned up.
	// The finalize phase cleans up the KV store on success, but resume needs
	// child_run_id to re-run merge/cleanup steps.
	if run.TaskID != "" {
		if _, ok, _ := r.Store.GetContextKey(ctx, run.TaskID, run.AttemptID, run.ID, "child_run_id"); !ok {
			if children, err := r.Store.ListChildRuns(ctx, run.ID); err == nil {
				// Find the most recent non-host child run (the container
				// workflow). Host children (like finalize) are not what
				// the merge script needs.
				for i := len(children) - 1; i >= 0; i-- {
					if !children[i].IsHost {
						_ = r.Store.SetContextKey(ctx, run.TaskID, run.AttemptID, run.ID, "child_run_id", children[i].ID)
						log.Printf("host workflow: restored child_run_id=%s from DB for resume", children[i].ID)
						break
					}
				}
			}
		}
	}

	// Restore ExtraEnv from the original run's context.
	extraEnv := r.ExtraEnv
	if len(extraEnv) == 0 {
		extraEnv = loadExtraEnv(ctx, r.Store, run.TaskID, run.AttemptID, run.ID)
	}

	// Reset run state
	run.State = domain.RunStateRunning
	run.ErrorMessage = ""
	run.CompletedAt = time.Time{}
	run.ActiveSteps = nil
	if err := r.Store.UpdateRun(ctx, run); err != nil {
		return nil, fmt.Errorf("updating run state: %w", err)
	}

	hostExec := &Executor{
		ProjectDir:   run.ProjectDir,
		MainDir:      MainWorktreeDir(run.ProjectDir),
		Store:        r.Store,
		PollStore:    pollStoreOf(r.Store),
		OutputDir:    outputDir,
		Wires:        wf.Wiring,
		HostRunID:    run.ID,
		TaskID:       r.TaskID,
		WorkflowName: wf.Name,
		ExtraEnv:     extraEnv,
	}

	// Configure agent from workflow-level host config
	if cmd := wf.Config["host.agent_command"]; cmd != "" {
		hostExec.AgentCommands = prompt.ParseCommands(cmd)
	}
	if args := wf.Config["host.agent_args"]; args != "" {
		hostExec.AgentArgs = strings.Fields(args)
	}

	// Build preloaded results from previously completed steps
	preloaded := buildPreloadedResults(run, wf, resumeFrom)

	// Configure the executor to know which step is being resumed (for prompt resume)
	hostExec.ResumeStep = resumeFrom

	var stepExec engine.StepExecutor = hostExec
	if r.Executor != nil {
		if cfg, ok := r.Executor.(engine.HostExecutorConfigurer); ok {
			cfg.SetHostExecutor(hostExec)
		}
		stepExec = r.Executor
	}

	var ulog *logstream.Writer
	w, err := logstream.NewAtDir(outputDir)
	if err != nil {
		log.Printf("host workflow [%s]: failed to create log writer: %v", run.ID, err)
	} else {
		ulog = w
	}

	// Register run in broadcaster so IsActive returns true for live-stream callers.
	if r.LogBroadcast != nil {
		r.LogBroadcast.Start(run.ID)
	}

	eng := engine.New(stepExec)
	eng.SetPreloadedResults(preloaded)
	eng.SetStatusHandler(&hostStatusHandler{
		projectDir:   run.ProjectDir,
		orchRunID:    run.ID,
		store:        r.Store,
		captures:     r.Captures,
		logBroadcast: r.LogBroadcast,
		outputDir:    outputDir,
		logWriter:    ulog,
		activityLog:  r.ActivityLog,
		taskID:       r.TaskID,
		attemptID:    r.AttemptID,
		workflowName: wf.Name,
	})

	engRun, runErr := eng.Run(ctx, wf)

	if ulog != nil {
		ulog.Close()
	}

	result := &RunResult{
		RunID:     run.ID,
		State:     domain.RunStateFailed,
		OutputDir: outputDir,
	}
	if engRun != nil {
		result.State = engRun.State
	}

	// Clean up containers held by the executor.
	if cc, ok := stepExec.(containerCleaner); ok {
		cc.Close(result.State == domain.RunStateSucceeded)
	}

	// Persist final state. Use context.Background() because ctx may have been
	// cancelled if the run was stopped externally (cloche stop). Skip
	// overwriting a Cancelled state set by StopRun.
	{
		cleanupCtx := context.Background()
		hostRun, _ := r.Store.GetRun(cleanupCtx, run.ID)
		if hostRun != nil {
			recordHostRunOutcome(hostRun, runErr, result.State, func() string { return r.describeFailure(ctx, engRun, run.ID) })
			hostRun.ActiveSteps = nil
			_ = r.Store.UpdateRun(cleanupCtx, hostRun)
		}
	}

	// Signal live-stream subscribers that this run is done.
	if r.LogBroadcast != nil {
		r.LogBroadcast.Finish(run.ID)
	}

	if runErr != nil {
		log.Printf("host workflow: resume of %q failed for %s: %v", wf.Name, run.ProjectDir, runErr)
		return result, runErr
	}

	// Clean up ephemeral runtime state on success.
	if run.TaskID != "" && result.State == domain.RunStateSucceeded {
		cleanupRunContext(context.Background(), r.Store, run.ProjectDir, run.TaskID, run.AttemptID)
	}

	log.Printf("host workflow: resume of %q completed for %s with state %s", wf.Name, run.ProjectDir, engRun.State)
	return result, nil
}

// ResumeRunAsNewAttempt resumes a failed host workflow run by creating a new
// run record under a new attempt (r.AttemptID must be the new attempt's ID).
// Step output files for successfully completed steps are copied from the old
// attempt's output directory to the new one so subsequent steps can read them.
// The old run is left in its failed state for lineage tracing.
func (r *Runner) ResumeRunAsNewAttempt(ctx context.Context, oldRun *domain.Run, resumeFrom, newRunID string) (*RunResult, error) {
	wf, err := findHostWorkflow(oldRun.ProjectDir, oldRun.WorkflowName)
	if err != nil {
		return nil, err
	}

	if _, ok := wf.Steps[resumeFrom]; !ok {
		return nil, fmt.Errorf("step %q not found in workflow %q", resumeFrom, oldRun.WorkflowName)
	}
	ctx = withRootEnv(ctx, oldRun.ProjectDir, oldRun.WorkflowName)

	// New attempt uses its own output directory.
	newOutputDir := filepath.Join(oldRun.ProjectDir, ".cloche", "logs", oldRun.TaskID, r.AttemptID)
	if err := os.MkdirAll(newOutputDir, 0755); err != nil {
		return nil, fmt.Errorf("creating output dir: %w", err)
	}

	// Copy step output files for successfully completed steps from the old
	// attempt's directory so downstream steps can read their predecessor outputs.
	if oldRun.TaskID != "" && oldRun.AttemptID != "" {
		oldOutputDir := filepath.Join(oldRun.ProjectDir, ".cloche", "logs", oldRun.TaskID, oldRun.AttemptID)
		copySuccessfulStepOutputs(oldRun, wf, resumeFrom, oldOutputDir, newOutputDir)
	}

	log.Printf("host workflow: resuming %q as new attempt (prev run %s → new run %s) for project %s",
		wf.Name, oldRun.ID, newRunID, oldRun.ProjectDir)

	// Restore child_run_id from the DB if the context store was cleaned up.
	if oldRun.TaskID != "" {
		if _, ok, _ := r.Store.GetContextKey(ctx, oldRun.TaskID, oldRun.AttemptID, oldRun.ID, "child_run_id"); !ok {
			if children, err := r.Store.ListChildRuns(ctx, oldRun.ID); err == nil {
				for i := len(children) - 1; i >= 0; i-- {
					if !children[i].IsHost {
						_ = r.Store.SetContextKey(ctx, oldRun.TaskID, r.AttemptID, newRunID, "child_run_id", children[i].ID)
						log.Printf("host workflow: restored child_run_id=%s from DB for resume", children[i].ID)
						break
					}
				}
			}
		}
	}

	// Restore ExtraEnv from the original run's context.
	extraEnv := r.ExtraEnv
	if len(extraEnv) == 0 {
		extraEnv = loadExtraEnv(ctx, r.Store, oldRun.TaskID, oldRun.AttemptID, oldRun.ID)
	}

	// Create new run record — the old run remains in its failed state.
	hostRun := domain.NewRun(newRunID, oldRun.WorkflowName)
	hostRun.ProjectDir = oldRun.ProjectDir
	hostRun.IsHost = true
	hostRun.TaskID = oldRun.TaskID
	hostRun.TaskTitle = oldRun.TaskTitle
	hostRun.AttemptID = r.AttemptID
	hostRun.ParentRunID = oldRun.ParentRunID
	hostRun.IsBuiltin = wf.Builtin
	hostRun.UserInitiated = oldRun.UserInitiated
	hostRun.Repository = oldRun.Repository
	hostRun.Repositories = oldRun.Repositories
	if err := r.Store.CreateRun(ctx, hostRun); err != nil {
		return nil, fmt.Errorf("creating resume run record: %w", err)
	}
	hostRun.Start()
	_ = r.Store.UpdateRun(ctx, hostRun)

	preloaded := buildPreloadedResults(oldRun, wf, resumeFrom)
	if replaysWorkflowStep(wf, preloaded) {
		err := r.carryChildKeys(ctx, oldRun, newRunID)
		if err == nil {
			err = r.carryCallResults(ctx, wf, preloaded, oldRun, newRunID)
		}
		if err != nil {
			hostRun.Fail(err.Error())
			_ = r.Store.UpdateRun(context.Background(), hostRun)
			return nil, err
		}
	}

	// Persist ExtraEnv so future resumes can restore it.
	saveExtraEnv(ctx, r.Store, oldRun.TaskID, r.AttemptID, newRunID, extraEnv)

	hostExec := &Executor{
		ProjectDir:   oldRun.ProjectDir,
		MainDir:      MainWorktreeDir(oldRun.ProjectDir),
		Store:        r.Store,
		PollStore:    pollStoreOf(r.Store),
		OutputDir:    newOutputDir,
		Wires:        wf.Wiring,
		HostRunID:    newRunID,
		TaskID:       r.TaskID,
		AttemptID:    r.AttemptID,
		WorkflowName: wf.Name,
		ExtraEnv:     extraEnv,
		ResumeStep:   resumeFrom,
	}

	if cmd := wf.Config["host.agent_command"]; cmd != "" {
		hostExec.AgentCommands = prompt.ParseCommands(cmd)
	}
	if args := wf.Config["host.agent_args"]; args != "" {
		hostExec.AgentArgs = strings.Fields(args)
	}

	var stepExec engine.StepExecutor = hostExec
	if r.Executor != nil {
		if cfg, ok := r.Executor.(engine.HostExecutorConfigurer); ok {
			cfg.SetHostExecutor(hostExec)
		}
		stepExec = r.Executor
	}

	var ulog *logstream.Writer
	w, err := logstream.NewAtDir(newOutputDir)
	if err != nil {
		log.Printf("host workflow [%s]: failed to create log writer: %v", newRunID, err)
	} else {
		ulog = w
	}

	if r.LogBroadcast != nil {
		r.LogBroadcast.Start(newRunID)
	}

	eng := engine.New(stepExec)
	eng.SetPreloadedResults(preloaded)
	eng.SetStatusHandler(&hostStatusHandler{
		projectDir:   oldRun.ProjectDir,
		orchRunID:    newRunID,
		store:        r.Store,
		captures:     r.Captures,
		logBroadcast: r.LogBroadcast,
		outputDir:    newOutputDir,
		logWriter:    ulog,
		activityLog:  r.ActivityLog,
		taskID:       r.TaskID,
		attemptID:    r.AttemptID,
		workflowName: wf.Name,
	})

	engRun, runErr := eng.Run(ctx, wf)

	if ulog != nil {
		ulog.Close()
	}

	result := &RunResult{
		RunID:     newRunID,
		State:     domain.RunStateFailed,
		OutputDir: newOutputDir,
	}
	if engRun != nil {
		result.State = engRun.State
	}

	// Clean up containers held by the executor.
	if cc, ok := stepExec.(containerCleaner); ok {
		cc.Close(result.State == domain.RunStateSucceeded)
	}

	// Persist final state using the new run record. Use context.Background()
	// because ctx may have been cancelled if the run was stopped externally
	// (cloche stop). Skip overwriting a Cancelled state set by StopRun.
	{
		cleanupCtx := context.Background()
		hostRunFinal, _ := r.Store.GetRun(cleanupCtx, newRunID)
		if hostRunFinal != nil {
			recordHostRunOutcome(hostRunFinal, runErr, result.State, func() string { return r.describeFailure(ctx, engRun, newRunID) })
			hostRunFinal.ActiveSteps = nil
			_ = r.Store.UpdateRun(cleanupCtx, hostRunFinal)
		}
	}

	if r.LogBroadcast != nil {
		r.LogBroadcast.Finish(newRunID)
	}

	if runErr != nil {
		log.Printf("host workflow: resume of %q (new attempt) failed for %s: %v", wf.Name, oldRun.ProjectDir, runErr)
		return result, runErr
	}

	if oldRun.TaskID != "" && result.State == domain.RunStateSucceeded {
		cleanupRunContext(context.Background(), r.Store, oldRun.ProjectDir, oldRun.TaskID, r.AttemptID)
	}

	log.Printf("host workflow: resume of %q (new attempt) completed for %s with state %s", wf.Name, oldRun.ProjectDir, engRun.State)
	return result, nil
}

// replaysWorkflowStep reports whether a resume reuses the result of a
// workflow_name step instead of running it again.
func replaysWorkflowStep(wf *domain.Workflow, preloaded map[string]string) bool {
	for name := range preloaded {
		if step := wf.Steps[name]; step != nil && step.Type == domain.StepTypeWorkflow {
			return true
		}
	}
	return false
}

// carryChildKeys copies the child_* keys the old run's sub-workflows published
// into the resumed run's context. The steps that wrote them are not run again,
// and steps such as merge cannot find the result branches without them.
func (r *Runner) carryChildKeys(ctx context.Context, oldRun *domain.Run, newRunID string) error {
	if oldRun.TaskID == "" {
		return nil
	}
	keys, err := r.Store.ListContextKeys(ctx, oldRun.TaskID, oldRun.AttemptID, oldRun.ID)
	if err != nil {
		return fmt.Errorf("listing the context of run %s: %w", oldRun.ID, err)
	}
	for _, key := range keys {
		if !strings.HasPrefix(key, "child_") {
			continue
		}
		value, ok, err := r.Store.GetContextKey(ctx, oldRun.TaskID, oldRun.AttemptID, oldRun.ID, key)
		if err != nil {
			return fmt.Errorf("reading %s of run %s: %w", key, oldRun.ID, err)
		}
		if !ok {
			continue
		}
		if err := r.Store.SetContextKey(ctx, oldRun.TaskID, r.AttemptID, newRunID, key, value); err != nil {
			return fmt.Errorf("carrying %s into resumed run %s: %w", key, newRunID, err)
		}
	}
	return nil
}

// carryCallResults gives the resumed run what the workflow_name steps it
// replays handed back: the files in the old run's temp_file_dir (answers and
// the like), copied into the new run's, and the KV keys each call declares as
// out: or copies with `from out.<key>`. Values naming a file in the old
// directory are repointed at the copy.
func (r *Runner) carryCallResults(ctx context.Context, wf *domain.Workflow, preloaded map[string]string, oldRun *domain.Run, newRunID string) error {
	if oldRun.TaskID == "" {
		return nil
	}
	oldTemp := filepath.Join(".cloche", "runs", oldRun.ID)
	newTemp := filepath.Join(".cloche", "runs", newRunID)
	if err := CopyRegularFiles(filepath.Join(oldRun.ProjectDir, oldTemp), filepath.Join(oldRun.ProjectDir, newTemp), false, ""); err != nil {
		return fmt.Errorf("copying the files of run %s: %w", oldRun.ID, err)
	}

	keys, err := callOutputKeys(oldRun.ProjectDir, wf, preloaded)
	if err != nil {
		return err
	}
	sep := string(filepath.Separator)
	for _, key := range keys {
		value, ok, err := r.Store.GetContextKey(ctx, oldRun.TaskID, oldRun.AttemptID, oldRun.ID, key)
		if err != nil {
			return fmt.Errorf("reading %s of run %s: %w", key, oldRun.ID, err)
		}
		if !ok {
			continue
		}
		value = strings.ReplaceAll(value, oldTemp+sep, newTemp+sep)
		if err := r.Store.SetContextKey(ctx, oldRun.TaskID, r.AttemptID, newRunID, key, value); err != nil {
			return fmt.Errorf("carrying %s into resumed run %s: %w", key, newRunID, err)
		}
	}
	return nil
}

// callOutputKeys lists the KV keys the replayed workflow_name steps of wf hand
// back to it. A call that no longer resolves is logged and contributes none.
func callOutputKeys(projectDir string, wf *domain.Workflow, preloaded map[string]string) ([]string, error) {
	project, err := FindAllWorkflows(projectDir)
	if err != nil {
		return nil, fmt.Errorf("loading workflows: %w", err)
	}
	reg, err := module.Load(projectDir)
	if err != nil {
		return nil, fmt.Errorf("loading modules: %w", err)
	}
	resolver := &module.Resolver{Registry: reg, Project: project, Builtin: builtin.Lookup}

	var keys []string
	for name := range preloaded {
		step := wf.Steps[name]
		if step == nil || step.Type != domain.StepTypeWorkflow {
			continue
		}
		stack := module.CallStack(nil).Push(reg.FrameFor(wf, step))
		resolved, err := resolver.ResolveSlot(stack, step.Config["workflow_name"])
		if err != nil {
			log.Printf("host workflow: resume: outputs of step %q are not carried: %v", name, err)
		} else if c := resolved.Workflow.Contract; c != nil {
			keys = append(keys, c.Out...)
		}
		for _, e := range step.With {
			if e.Source == domain.WithOut && !e.Env {
				keys = append(keys, e.Key)
			}
		}
	}
	return keys, nil
}

// CopyRegularFiles copies the regular files under src to the same places under
// dst. A file dst already has is kept unless overwrite is set, and the
// directory src/skip is left out ("" skips none). Symlinks and other
// non-regular files are skipped: containers can write these trees, and a link
// could name any host file. A missing src, or one that is not a real
// directory, copies nothing.
func CopyRegularFiles(src, dst string, overwrite bool, skip string) error {
	if info, err := os.Lstat(src); errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
		return nil
	} else if err != nil {
		return err
	}
	return filepath.WalkDir(src, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if e.IsDir() {
			if rel == skip {
				return filepath.SkipDir
			}
			return os.MkdirAll(target, 0755)
		}
		if !e.Type().IsRegular() {
			return nil
		}
		if _, err := os.Lstat(target); err == nil && !overwrite {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0644)
	})
}

// copySuccessfulStepOutputs copies step output files for steps that completed
// successfully before the resume point from oldDir to newDir. This gives the
// new attempt access to prior step outputs without re-executing those steps.
func copySuccessfulStepOutputs(run *domain.Run, wf *domain.Workflow, resumeFrom, oldDir, newDir string) {
	preloaded := buildPreloadedResults(run, wf, resumeFrom)
	for stepName := range preloaded {
		// A workflow step's directory holds the logs of the steps it called.
		if wf.Steps[stepName] != nil && wf.Steps[stepName].Type == domain.StepTypeWorkflow {
			if err := CopyRegularFiles(filepath.Join(oldDir, stepName), filepath.Join(newDir, stepName), false, ""); err != nil {
				log.Printf("host workflow: copying the logs of step %q: %v", stepName, err)
			}
		}
		srcPath := filepath.Join(oldDir, stepName+".log")
		data, err := os.ReadFile(srcPath)
		if err != nil {
			continue // no output file for this step (e.g. workflow steps that only write run ID)
		}
		dstPath := filepath.Join(newDir, stepName+".log")
		_ = os.WriteFile(dstPath, data, 0644)
	}
}

// CallExecutions returns a copy of run holding only the step executions of the
// call at path calls, under their own names, for replaying that workflow.
func CallExecutions(run *domain.Run, calls []string) *domain.Run {
	prefix := domain.QualifiedStepName(calls, "")
	scoped := *run
	scoped.StepExecutions = nil
	for _, exec := range run.StepExecutions {
		name, ok := strings.CutPrefix(exec.StepName, prefix)
		if !ok || strings.Contains(name, domain.CallPathSep) {
			continue
		}
		inner := *exec
		inner.StepName = name
		scoped.StepExecutions = append(scoped.StepExecutions, &inner)
	}
	return &scoped
}

// BuildPreloadedResults creates a map of step results for steps that completed
// before the resume point. It walks the workflow graph from the entry step,
// collecting results from the run's StepExecutions. Steps at or beyond
// resumeFrom are excluded so the engine re-executes them.
func BuildPreloadedResults(run *domain.Run, wf *domain.Workflow, resumeFrom string) map[string]string {
	return buildPreloadedResults(run, wf, resumeFrom)
}

// buildPreloadedResults creates a map of step results for steps that completed
// before the resume point. It walks the workflow graph from the entry step,
// collecting results from the run's StepExecutions.
func buildPreloadedResults(run *domain.Run, wf *domain.Workflow, resumeFrom string) map[string]string {
	// Build step result map from the run's executions
	stepResults := make(map[string]string)
	for _, exec := range run.StepExecutions {
		if exec.Result != "" && exec.Result != "error" {
			stepResults[exec.StepName] = exec.Result
		}
	}

	preloaded := make(map[string]string)
	visited := make(map[string]bool)
	var walk func(stepName string)
	walk = func(stepName string) {
		if visited[stepName] || stepName == resumeFrom {
			return
		}
		visited[stepName] = true

		result, ok := stepResults[stepName]
		if !ok {
			return
		}
		preloaded[stepName] = result

		nextSteps, err := wf.NextSteps(stepName, result)
		if err != nil {
			return
		}
		for _, next := range nextSteps {
			if next != domain.StepDone && next != domain.StepAbort {
				walk(next)
			}
		}
	}

	walk(wf.EntryStep)
	return preloaded
}

// RunListTasksWorkflow executes the list-tasks workflow and returns the
// discovered tasks. No run record is created for list-tasks executions since
// they are polling operations that would otherwise clutter the run history.
func RunListTasksWorkflow(ctx context.Context, runner *Runner, projectDir string) ([]Task, *RunResult, error) {
	runner.SkipRunRecord = true
	// A synthetic KV namespace lets the workflow write its tasks_path output.
	kvTask := "list-tasks"
	kvAttempt := domain.GenerateAttemptID()
	runner.KVTaskID, runner.KVAttemptID = kvTask, kvAttempt
	if runner.Store != nil {
		defer func() { _ = runner.Store.DeleteContextKeys(context.Background(), kvTask, kvAttempt) }()
	}
	result, err := runner.RunNamed(ctx, projectDir, SlotListTasks)
	if result != nil && result.tmpOutputDir != "" {
		defer os.RemoveAll(result.tmpOutputDir)
	}
	if err != nil {
		return nil, nil, err
	}
	if result.State != domain.RunStateSucceeded {
		return nil, result, fmt.Errorf("list-tasks workflow failed with state %s", result.State)
	}

	// Preferred: the tasks_path output names a JSONL file.
	if runner.Store != nil {
		if p, ok, _ := runner.Store.GetContextKey(ctx, kvTask, kvAttempt, result.RunID, "tasks_path"); ok && p != "" {
			if !filepath.IsAbs(p) {
				p = filepath.Join(MainWorktreeDir(projectDir), p)
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return nil, result, fmt.Errorf("reading tasks_path %s: %w", p, err)
			}
			tasks, err := ParseTasksJSONL(string(data))
			return tasks, result, err
		}
	}

	// Fallback: JSONL on the final step's stdout.
	tasks, err := ReadListTasksOutput(result.OutputDir)
	if err != nil {
		return nil, result, err
	}
	return tasks, result, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

const extraEnvContextKey = "extra_env"

// saveExtraEnv persists the runner's ExtraEnv into the KV store so that
// resume can restore them.
func saveExtraEnv(ctx context.Context, store ports.RunStore, taskID, attemptID, runID string, env []string) {
	if len(env) == 0 || store == nil {
		return
	}
	joined := strings.Join(env, "\n")
	_ = store.SetContextKey(ctx, taskID, attemptID, runID, extraEnvContextKey, joined)
}

// loadExtraEnv restores ExtraEnv from the KV store.
func loadExtraEnv(ctx context.Context, store ports.RunStore, taskID, attemptID, runID string) []string {
	if store == nil {
		return nil
	}
	val, ok, err := store.GetContextKey(ctx, taskID, attemptID, runID, extraEnvContextKey)
	if err != nil || !ok || val == "" {
		return nil
	}
	return strings.Split(val, "\n")
}

// cleanupRunContext removes all KV pairs for the attempt and deletes the
// ephemeral .cloche/runs/<taskID>/ directory (used for prompt.txt).
func cleanupRunContext(ctx context.Context, store ports.RunStore, projectDir, taskID, attemptID string) {
	if store != nil {
		_ = store.DeleteContextKeys(ctx, taskID, attemptID)
	}
	runDir := filepath.Join(projectDir, ".cloche", "runs", taskID)
	_ = os.RemoveAll(runDir)
}

// describeFailure is describeStepFailure plus why the run's repo list couldn't
// be resolved, when that's what failed the step.
func (r *Runner) describeFailure(ctx context.Context, run *domain.Run, runID string) string {
	msg := describeStepFailure(run)
	if r.Store == nil {
		return msg
	}
	if reason, ok, err := r.Store.GetContextKey(ctx, r.TaskID, r.AttemptID, runID, domain.RepoErrorKey); err == nil && ok && reason != "" {
		return msg + ": " + reason
	}
	return msg
}

// describeStepFailure builds a human-readable error message for a host
// workflow run that ended in RunStateFailed via a normal `fail -> abort`
// wire rather than a Go-level error from the engine. Without this, such runs
// call hostRun.Complete(Failed) with an empty ErrorMessage — the run shows
// up as failed but with no indication of which step or why, both in `cloche
// list --runs` and in the console's Needs you / builtin-failures item.
func describeStepFailure(run *domain.Run) string {
	if run == nil {
		return "workflow aborted"
	}
	stepName := run.FindFirstFailedStep()
	if stepName == "" {
		return "workflow aborted"
	}
	for _, se := range run.StepExecutions {
		if se.StepName == stepName {
			return fmt.Sprintf("step %q returned %q", stepName, se.Result)
		}
	}
	return fmt.Sprintf("step %q failed", stepName)
}

// withRootEnv adds to ctx the project settings (module block, root bind) of
// the host workflow that name resolves to, for runs started by name.
func withRootEnv(ctx context.Context, projectDir, name string) context.Context {
	res, err := resolvePhase(projectDir, name)
	if err != nil {
		return ctx // findHostWorkflow reports what matters
	}
	return module.WithEnv(ctx, res.Env)
}

// findHostWorkflow searches all .cloche files in a project for a host workflow
// with the given name. A workflow is a host workflow if it contains a "host { }"
// block in its definition.
func findHostWorkflow(projectDir, workflowName string) (*domain.Workflow, error) {
	// A root bind (project.cloche) can redirect the name to another workflow,
	// e.g. a module export.
	wf, err := ResolvePhase(projectDir, workflowName)
	if err == nil {
		return wf, nil
	}
	if !errors.Is(err, module.ErrSlotNotFound) && !errors.Is(err, errNotHostWorkflow) {
		return nil, err
	}

	// A user workflow replaces a project one of the same name.
	userDir := config.UserDir(projectDir)
	for _, uw := range config.UserWorkflowFiles(userDir) {
		if uw.Name == workflowName {
			if uw.Workflow.Location == domain.LocationHost {
				uw.Workflow.ResolveAgents()
				return uw.Workflow, nil
			}
			return nil, fmt.Errorf("host workflow %q not found in any .cloche file", workflowName)
		}
	}

	clocheDir := filepath.Join(projectDir, ".cloche")
	entries, _ := filepath.Glob(filepath.Join(clocheDir, "*.cloche"))

	for _, path := range entries {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		workflows, err := dsl.ParseAll(string(data), dsl.WithSourceFile(path))
		if err != nil {
			continue
		}
		if wf, ok := workflows[workflowName]; ok && wf.Location == domain.LocationHost {
			wf.ResolveAgents()
			return wf, nil
		}
	}

	if wf, ok := builtin.Lookup(workflowName); ok && wf.Location == domain.LocationHost {
		wf.ResolveAgents()
		return wf, nil
	}

	return nil, fmt.Errorf("host workflow %q not found in any .cloche file", workflowName)
}

// FindAllWorkflows returns all workflows across all .cloche files, keyed by name.
// Returns an error if the same workflow name appears in more than one file.
func FindAllWorkflows(projectDir string) (map[string]*domain.Workflow, error) {
	clocheDir := filepath.Join(projectDir, ".cloche")
	entries, err := filepath.Glob(filepath.Join(clocheDir, "*.cloche"))
	if err != nil {
		return nil, err
	}

	all := make(map[string]*domain.Workflow)
	// Track which file each workflow name came from for duplicate detection.
	seenIn := make(map[string]string)

	for _, path := range entries {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		workflows, err := dsl.ParseAll(string(data), dsl.WithSourceFile(path))
		if err != nil {
			continue
		}
		filename := filepath.Base(path)
		for name, wf := range workflows {
			if prev, exists := seenIn[name]; exists {
				return nil, fmt.Errorf("duplicate workflow name %q: defined in both %s and %s", name, prev, filename)
			}
			seenIn[name] = filename
			wf.ResolveAgents()
			all[name] = wf
		}
	}

	// User workflows replace same-named project ones and add new ones.
	for _, uw := range config.UserWorkflowFiles(config.UserDir(projectDir)) {
		uw.Workflow.ResolveAgents()
		all[uw.Name] = uw.Workflow
	}

	for name, wf := range builtin.All() {
		if _, exists := all[name]; exists {
			continue
		}
		wf.ResolveAgents()
		all[name] = wf
	}

	return all, nil
}

// FindHostWorkflows returns all host workflows across all .cloche files.
func FindHostWorkflows(projectDir string) (map[string]*domain.Workflow, error) {
	all, err := FindAllWorkflows(projectDir)
	if err != nil {
		return nil, err
	}

	host := make(map[string]*domain.Workflow, len(all))
	for name, wf := range all {
		if wf.Location == domain.LocationHost {
			host[name] = wf
		}
	}
	return host, nil
}

// hostStatusHandler logs host workflow step events and persists them to the store.
// It mirrors the container-side status pipeline: saving captures and publishing
// to the log broadcaster so that cloche logs works identically for host runs.
type hostStatusHandler struct {
	projectDir     string
	orchRunID      string
	store          ports.RunStore
	captures       ports.CaptureStore
	logBroadcast   *logstream.Broadcaster
	outputDir      string
	logWriter      *logstream.Writer   // persists log entries to full.log
	activityLog    *activitylog.Logger // optional: records step events to activity.log
	taskID         string              // propagated to activity log entries
	attemptID      string              // propagated to activity log entries
	workflowName   string              // propagated to activity log entries
	stepLogOffsets map[string]int64    // tracks bytes already written to full.log per step
}

func (h *hostStatusHandler) OnStepStart(_ *domain.Run, step *domain.Step) {
	now := time.Now()
	log.Printf("host workflow [%s]: step %q started", h.orchRunID, step.Name)
	if h.store != nil {
		if r, err := h.store.GetRun(context.Background(), h.orchRunID); err == nil {
			r.RecordStepStart(step.Name)
			_ = h.store.UpdateRun(context.Background(), r)
		}
	}
	if h.captures != nil {
		_ = h.captures.SaveCapture(context.Background(), h.orchRunID, &domain.StepExecution{
			StepName:  step.Name,
			StartedAt: now,
		})
	}
	if h.logWriter != nil {
		h.logWriter.Log(logstream.TypeStatus, "step_started: "+step.Name)
	}
	if h.logBroadcast != nil {
		h.logBroadcast.Publish(h.orchRunID, logstream.LogLine{
			Timestamp: now.Format(time.RFC3339),
			Type:      "status",
			Content:   "step_started: " + step.Name,
			StepName:  step.Name,
			RunID:     h.orchRunID,
		})
	}
	if h.activityLog != nil {
		_ = h.activityLog.Append(activitylog.Entry{
			Timestamp:    now,
			Kind:         activitylog.KindStepStarted,
			TaskID:       h.taskID,
			AttemptID:    h.attemptID,
			WorkflowName: h.workflowName,
			StepName:     step.Name,
		})
	}
}

func (h *hostStatusHandler) OnStepComplete(_ *domain.Run, step *domain.Step, result string, usage *domain.TokenUsage) {
	now := time.Now()
	log.Printf("host workflow [%s]: step %q completed with result %q", h.orchRunID, step.Name, result)
	if h.store != nil {
		if r, err := h.store.GetRun(context.Background(), h.orchRunID); err == nil {
			r.RecordStepComplete(step.Name, result)
			_ = h.store.UpdateRun(context.Background(), r)
		}
	}
	if h.captures != nil {
		_ = h.captures.SaveCapture(context.Background(), h.orchRunID, &domain.StepExecution{
			StepName:    step.Name,
			Result:      result,
			CompletedAt: now,
			Usage:       usage,
		})
	}
	if h.activityLog != nil {
		_ = h.activityLog.Append(activitylog.Entry{
			Timestamp:    now,
			Kind:         activitylog.KindStepCompleted,
			TaskID:       h.taskID,
			AttemptID:    h.attemptID,
			WorkflowName: h.workflowName,
			StepName:     step.Name,
			Result:       result,
		})
	}
	// Read only new step output (delta since last invocation) for logging/broadcasting.
	// Step logs accumulate across loop iterations; tracking the offset prevents
	// duplicating earlier iterations in full.log.
	var stepOutput string
	outputPath := filepath.Join(h.outputDir, step.Name+".log")
	if data, err := os.ReadFile(outputPath); err == nil && len(data) > 0 {
		if h.stepLogOffsets == nil {
			h.stepLogOffsets = make(map[string]int64)
		}
		offset := h.stepLogOffsets[step.Name]
		if offset > int64(len(data)) {
			// The log was rewritten (e.g. a retried workflow step starts its
			// sub-workflow's log afresh): read it from the start.
			offset = 0
		}
		if newData := data[offset:]; len(newData) > 0 {
			stepOutput = string(newData)
			h.stepLogOffsets[step.Name] = int64(len(data))
		}
	}
	if h.logWriter != nil {
		if stepOutput != "" {
			if step.Type == domain.StepTypeWorkflow {
				// Sub-workflow content is already formatted ([ts] [type] content
				// for container workflows, or aggregated plain text for host
				// workflows). Append it directly so the outer full.log retains
				// the original type markers and the web UI/CLI can parse them
				// without an extra [script] wrapper.
				h.logWriter.Append(stepOutput)
			} else {
				h.logWriter.Log(logstream.TypeScript, stepOutput)
			}
		}
		h.logWriter.Log(logstream.TypeStatus, "step_completed: "+step.Name+" -> "+result)
	}
	if h.logBroadcast != nil {
		// For workflow steps the inner sub-workflow already broadcast its events
		// (host sub-workflows via innerHostStatusHandler, container sub-workflows
		// via AgentSession StepLog messages). Publishing the batch output again
		// here would duplicate content for live-stream subscribers.
		if stepOutput != "" && step.Type != domain.StepTypeWorkflow {
			h.logBroadcast.Publish(h.orchRunID, logstream.LogLine{
				Timestamp: now.Format(time.RFC3339),
				Type:      "script",
				Content:   stepOutput,
				StepName:  step.Name,
				RunID:     h.orchRunID,
			})
		}
		h.logBroadcast.Publish(h.orchRunID, logstream.LogLine{
			Timestamp: now.Format(time.RFC3339),
			Type:      "status",
			Content:   "step_completed: " + step.Name + " -> " + result,
			StepName:  step.Name,
			RunID:     h.orchRunID,
		})
	}
}

func (h *hostStatusHandler) OnStepSkipped(_ *domain.Run, step *domain.Step, wire string) {
	now := time.Now()
	log.Printf("host workflow [%s]: step %q skipped, wire %q", h.orchRunID, step.Name, wire)
	if h.store != nil {
		if r, err := h.store.GetRun(context.Background(), h.orchRunID); err == nil {
			r.RecordStepSkipped(step.Name, wire)
			_ = h.store.UpdateRun(context.Background(), r)
		}
	}
	if h.captures != nil {
		_ = h.captures.SaveCapture(context.Background(), h.orchRunID, &domain.StepExecution{
			StepName:    step.Name,
			Result:      wire,
			Skipped:     true,
			CompletedAt: now,
		})
	}
	if h.activityLog != nil {
		_ = h.activityLog.Append(activitylog.Entry{
			Timestamp:    now,
			Kind:         activitylog.KindStepCompleted,
			TaskID:       h.taskID,
			AttemptID:    h.attemptID,
			WorkflowName: h.workflowName,
			StepName:     step.Name,
			Result:       domain.StepStatusSkipped,
		})
	}
	if h.logWriter != nil {
		h.logWriter.Log(logstream.TypeStatus, "step_skipped: "+step.Name+" -> "+wire)
	}
	if h.logBroadcast != nil {
		h.logBroadcast.Publish(h.orchRunID, logstream.LogLine{
			Timestamp: now.Format(time.RFC3339),
			Type:      "status",
			Content:   "step_skipped: " + step.Name + " -> " + wire,
			StepName:  step.Name,
			RunID:     h.orchRunID,
		})
	}
}

func (h *hostStatusHandler) OnRunComplete(run *domain.Run) {
	log.Printf("host workflow [%s]: run completed with state %s", h.orchRunID, run.State)
}

// recordHostRunOutcome sets the stored host run's final state. A run already
// cancelled (by StopRun) is left alone. A parked run is left alone only when
// the park is what ended the engine (state parked, or cancelled by the park);
// a workflow that reached its own end (e.g. dev failed, unclaim succeeded) is
// recorded even if the stored row was parked meanwhile, or the row would stay
// active forever. A run the daemon's shutdown
// stopped is cancelled with the shutdown marker, so the next daemon's startup
// releases its task (the run's own unclaim step never ran). describeFailure
// supplies the message for a failed run with no engine error.
func recordHostRunOutcome(hostRun *domain.Run, runErr error, state domain.RunState, describeFailure func() string) {
	if hostRun.State == domain.RunStateCancelled {
		return
	}
	// A budget park is deliberate: the killed step may report fail and the
	// workflow unclaim and abort, but the resumable park must survive.
	if ports.IsBudgetParked(hostRun) {
		return
	}
	if hostRun.State == domain.RunStateParked &&
		(state == domain.RunStateParked || state == domain.RunStateCancelled || errors.Is(runErr, context.Canceled)) {
		return
	}
	switch {
	case errors.Is(runErr, engine.ErrDaemonShutdown):
		hostRun.CancelForShutdown()
	case runErr != nil:
		hostRun.Fail(runErr.Error())
	case state == domain.RunStateFailed:
		hostRun.Fail(describeFailure())
	default:
		hostRun.Complete(state)
	}
}
