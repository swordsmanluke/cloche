package grpc

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"sync"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// A container workflow started directly (`cloche run <workflow>`) is driven by
// the daemon: the engine walks the workflow here, container steps go to the
// agent over the container pool, and workflow_name steps run as they do under
// a host workflow, so a called host workflow runs on the host while the
// container stays up. The run record stays a container run, with its result
// branch "cloche/<run-id>".

// directRun is one daemon-driven execution of a directly started container run.
type directRun struct {
	run  *domain.Run
	wf   *domain.Workflow
	exec *DaemonExecutor

	image         string // requested or project image of a fresh start
	imageOverride bool   // image came from the request
	startStep     string
	extraEnv      []string

	// ownsAttempt is false when the run joined the attempt of the run that
	// started it, which then records how the attempt ends.
	ownsAttempt bool
}

// startDirectRun starts driving a new run of the container workflow wf.
func (s *ClocheServer) startDirectRun(run *domain.Run, wf *domain.Workflow, image, startStep string, inheritedAttempt bool, req *pb.RunWorkflowRequest) {
	exec := s.daemonExecutorFor(run.ProjectDir, run.TaskID, run.AttemptID).(*DaemonExecutor)
	exec.keepContainer = req.KeepContainer
	exec.prompt = req.Prompt
	if inheritedAttempt {
		exec.poolScope = run.AttemptID + "+" + run.ID
	}
	s.goDirectRun(&directRun{
		run:           run,
		wf:            wf,
		exec:          exec,
		image:         image,
		imageOverride: req.Image != "",
		startStep:     startStep,
		extraEnv:      envMapToSlice(req.Env),
		ownsAttempt:   !inheritedAttempt,
	})
}

// goDirectRun registers the run's cancel func, so `cloche stop` and daemon
// shutdown reach it from the moment this returns, and runs it.
func (s *ClocheServer) goDirectRun(r *directRun) {
	ctx, cancel := s.hostRunContext()
	runID := r.run.ID
	s.mu.Lock()
	s.hostCancels[runID] = cancel
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.hostCancels, runID)
			if containerID, ok := s.runIDs[runID]; ok {
				delete(s.containerRun, containerID)
				delete(s.runIDs, runID)
			}
			s.mu.Unlock()
			cancel()
		}()
		s.driveDirectRun(ctx, r)
	}()
}

func (s *ClocheServer) driveDirectRun(ctx context.Context, r *directRun) {
	bg := context.Background()
	runID, projectDir := r.run.ID, r.run.ProjectDir
	outputDir := runLogDir(r.run, projectDir, runID)
	if s.logBroadcast != nil {
		s.logBroadcast.Start(runID)
	}

	hostExec := s.calledHostExecutor(bg, r.run, r.wf, outputDir)
	hostExec.ExtraEnv = r.extraEnv
	r.exec.SetHostExecutor(hostExec)
	register := r.exec.onContainerStart
	r.exec.onContainerStart = func(containerID string) {
		register(containerID)
		s.mu.Lock()
		s.runIDs[runID] = containerID
		s.mu.Unlock()
	}

	if err := s.prepareDirectRun(ctx, r); err != nil {
		s.failUnstartedRun(bg, runID, err)
		if r.ownsAttempt {
			s.completeAttemptRecord(r.run.AttemptID, domain.RunStateFailed)
		}
		s.TriggerAttentionRefresh(projectDir)
		return
	}

	exec := &directExecutor{DaemonExecutor: r.exec}
	eng := engine.New(exec)
	eng.SetStatusHandler(&directStatusHandler{s: s, runID: runID})
	if r.startStep != "" {
		eng.SetStartStep(r.startStep)
	}
	result, runErr := eng.Run(ctx, r.wf)

	state := domain.RunStateFailed
	if result != nil {
		state = result.State
	}
	// Parked (a budget park or a reserved "parked" step result): the run
	// record already says so.
	if state == domain.RunStateParked {
		r.exec.Close(false)
		if s.logBroadcast != nil {
			s.logBroadcast.Finish(runID)
		}
		return
	}

	refused := s.collectDirectResults(r, outputDir, state)
	if refused != nil {
		log.Printf("ERROR run %s: %v", runID, refused)
		state = domain.RunStateFailed
	}

	run, err := s.store.GetRun(bg, runID)
	if err != nil {
		log.Printf("run %s: recording the result: %v", runID, err)
		r.exec.Close(false)
		return
	}
	// `cloche stop` and a budget park have recorded their own state.
	if run.State != domain.RunStateCancelled && run.State != domain.RunStateParked {
		switch cause := errors.Join(runErr, exec.err(), refused); {
		case state == domain.RunStateSucceeded && runErr == nil:
			run.Complete(domain.RunStateSucceeded)
		case cause != nil:
			run.Fail(cause.Error())
		default:
			run.Complete(domain.RunStateFailed)
		}
	}
	run.ActiveSteps = nil
	if err := s.store.UpdateRun(bg, run); err != nil {
		log.Printf("run %s: recording the result: %v", runID, err)
	}
	if s.logBroadcast != nil {
		s.logBroadcast.Finish(runID)
	}

	// Removes the containers of a successful run and keeps those of a failed
	// one (and of --keep-container).
	r.exec.Close(run.State == domain.RunStateSucceeded)

	// A container that never became an agent is a broken setup, which every
	// further task would hit too.
	if len(r.exec.sessionErrs) > 0 && run.State == domain.RunStateFailed {
		s.stopProjectLoop(projectDir, fmt.Sprintf("container failed to start for run %s: %s", runID, run.ErrorMessage))
	}
	// A budget-parked run is resumed later; its attempt has not ended.
	if r.ownsAttempt && run.State != domain.RunStateParked {
		s.completeAttemptRecord(run.AttemptID, run.State)
	}
	s.TriggerAttentionRefresh(projectDir)
}

// prepareDirectRun resolves what a new run needs before its first step: its
// image (built here so the build output is live in the run's log), the commit
// its containers are seeded with, and the branches its results land on.
func (s *ClocheServer) prepareDirectRun(ctx context.Context, r *directRun) error {
	d := r.exec
	runID, projectDir := r.run.ID, r.run.ProjectDir

	// An image named on the request wins over the workflow's own.
	if r.imageOverride || workflowImageRef(r.wf, d.allWFs) == "" {
		image, err := resolveImageTemplate(ctx, r.image, host.NewKVReader(s.store, r.run.TaskID, r.run.AttemptID, runID))
		if err != nil {
			return err
		}
		if r.imageOverride {
			wf := *r.wf
			wf.Config = maps.Clone(r.wf.Config)
			if wf.Config == nil {
				wf.Config = map[string]string{}
			}
			wf.Config["container.image"] = image
			r.wf = &wf
		} else {
			d.image = image
		}
	}
	entry := r.wf.EntryStep
	if r.startStep != "" {
		entry = r.startStep
	}
	step := r.wf.Steps[entry]
	if step == nil {
		return fmt.Errorf("step %q not found in workflow %q", entry, r.wf.Name)
	}
	if ensurer, ok := s.container.(ports.ImageEnsurer); ok && step.Type != domain.StepTypeWorkflow {
		spec, err := d.imageSpecFor(ctx, r.wf, step)
		if err != nil {
			return err
		}
		if err := s.ensureImageForRun(ctx, runID, r.run, ensurer, projectDir, spec); err != nil {
			s.stopProjectLoop(projectDir, fmt.Sprintf("image build failed for run %s: %v", runID, err))
			return err
		}
	}

	sel, err := d.attemptRepoSelection(ctx)
	if err != nil {
		return err
	}
	if err := d.pinBaseSeed(ctx); err != nil {
		return err
	}
	seed := d.pushSeedFor(r.wf, sel)
	var baseSHA string
	if seed != nil {
		baseSHA = seed.CommitFor("")
	}

	run, err := s.store.GetRun(ctx, runID)
	if err != nil {
		return fmt.Errorf("loading run: %w", err)
	}
	run.Start()
	run.BaseSHA = baseSHA
	if err := s.store.UpdateRun(ctx, run); err != nil {
		return fmt.Errorf("starting run: %w", err)
	}

	s.prepareResultBranches(ctx, runID, projectDir, baseSHA, d.baseBranch, sel, seed)
	return nil
}

// collectDirectResults copies logs and results out of the run's container. It
// returns why a result was refused, if it was.
func (s *ClocheServer) collectDirectResults(r *directRun, outputDir string, state domain.RunState) error {
	bg := context.Background()
	runID, projectDir := r.run.ID, r.run.ProjectDir
	key := r.exec.extractionKey(bg, r.wf)
	session := s.pool.GetSession(key)
	if session == nil {
		r.exec.writeSessionErrLog(key, r.wf.EntryStep)
		return nil
	}
	s.collectContainerArtifacts(bg, runID, session.ContainerID, r.wf.Name, outputDir)

	// The result is the container's whole tree, so it may only be committed
	// onto the commit that container was seeded with.
	run, err := s.store.GetRun(bg, runID)
	if err != nil {
		return fmt.Errorf("loading run to check its seeded base: %w", err)
	}
	if run.BaseSHA != "" {
		if err := checkSeededBase(session, resolvedRepo{}, run.BaseSHA); err != nil {
			return err
		}
	}
	label := "failed"
	if state == domain.RunStateSucceeded {
		label = "succeeded"
	}
	s.extractRunResults(bg, runID, session.ContainerID, projectDir, r.wf.Name, label)
	s.mu.Lock()
	delete(s.extractWorktrees, runID)
	delete(s.nestedWorktrees, runID)
	s.mu.Unlock()
	return nil
}

// calledHostExecutor runs the host workflows a container run's workflow_name
// steps call: their steps, KV and "waiting" state belong to that run.
func (s *ClocheServer) calledHostExecutor(ctx context.Context, run *domain.Run, wf *domain.Workflow, outputDir string) *host.Executor {
	polls, _ := s.store.(ports.PollStore)
	return &host.Executor{
		PollStore:         polls,
		ProjectDir:        run.ProjectDir,
		MainDir:           host.MainWorktreeDir(run.ProjectDir),
		Store:             s.store,
		OutputDir:         outputDir,
		Wires:             wf.Wiring,
		HostRunID:         run.ID,
		TaskID:            run.TaskID,
		AttemptID:         run.AttemptID,
		WorkflowName:      wf.Name,
		Repos:             attemptRepos(ctx, s.store, run.AttemptID),
		IntentTrackingOff: wf.Config["intent_tracking"] == "false",
	}
}

// directExecutor keeps the last step error, which the engine otherwise only
// logs when the workflow wires the step's "fail" result.
type directExecutor struct {
	*DaemonExecutor

	mu      sync.Mutex
	lastErr error
}

func (e *directExecutor) Execute(ctx context.Context, step *domain.Step) (domain.StepResult, error) {
	res, err := e.DaemonExecutor.Execute(ctx, step)
	if err != nil {
		e.mu.Lock()
		e.lastErr = err
		e.mu.Unlock()
	}
	return res, err
}

func (e *directExecutor) err() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastErr
}

// directStatusHandler records the run's workflow_name steps. Container steps
// are recorded as the agent reports them (see AgentSession).
type directStatusHandler struct {
	s     *ClocheServer
	runID string
}

func (h *directStatusHandler) OnStepStart(_ *domain.Run, step *domain.Step) {
	if step.Type == domain.StepTypeWorkflow {
		h.s.recordStepStart(context.Background(), h.runID, step.Name)
	}
}

func (h *directStatusHandler) OnStepComplete(_ *domain.Run, step *domain.Step, result string, _ *domain.TokenUsage) {
	if step.Type == domain.StepTypeWorkflow {
		h.s.recordStepComplete(context.Background(), h.runID, step.Name, &pb.StepResult{Result: result})
	}
}

func (h *directStatusHandler) OnStepSkipped(_ *domain.Run, step *domain.Step, wire string) {
	if step.Type == domain.StepTypeWorkflow {
		h.s.recordStepComplete(context.Background(), h.runID, step.Name, &pb.StepResult{Result: wire, Skipped: true})
	}
}

func (h *directStatusHandler) OnRunComplete(_ *domain.Run) {}
