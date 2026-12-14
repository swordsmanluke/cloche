package grpc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	osExec "os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/activitylog"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/logstream"
	"github.com/swordsmanluke/cloche/internal/module"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// buildHostWFForTest creates a minimal host workflow with one script step.
func buildHostWFForTest(name string) *domain.Workflow {
	return &domain.Workflow{
		Name:     name,
		Location: domain.LocationHost,
		Steps: map[string]*domain.Step{
			"step1": {
				Name:    "step1",
				Type:    domain.StepTypeScript,
				Results: []string{"success"},
				Config:  map[string]string{"run": "echo ok"},
			},
		},
		Wiring:    []domain.Wire{{From: "step1", Result: "success", To: domain.StepDone}},
		EntryStep: "step1",
	}
}

// buildContainerWFForTest creates a minimal container workflow.
func buildContainerWFForTest(name string) *domain.Workflow {
	return &domain.Workflow{
		Name:     name,
		Location: domain.LocationContainer,
		Steps: map[string]*domain.Step{
			"step1": {
				Name:    "step1",
				Type:    domain.StepTypeAgent,
				Results: []string{"success"},
				Config:  map[string]string{},
			},
		},
		Wiring:    []domain.Wire{{From: "step1", Result: "success", To: domain.StepDone}},
		EntryStep: "step1",
	}
}

// TestDaemonExecutor_ErrorWhenNoWorkflowInContext verifies that Execute returns
// an error for non-workflow steps when no workflow is in the context.
func TestDaemonExecutor_ErrorWhenNoWorkflowInContext(t *testing.T) {
	de := NewDaemonExecutor(DaemonExecutorConfig{
		ProjectDir: t.TempDir(),
		AttemptID:  "att1",
		AllWFs:     map[string]*domain.Workflow{},
	})

	step := &domain.Step{
		Name:    "step1",
		Type:    domain.StepTypeScript,
		Results: []string{"success"},
		Config:  map[string]string{},
	}

	_, err := de.Execute(context.Background(), step)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no workflow in context")
}

// TestDaemonExecutor_WorkflowStep_MissingWorkflowName verifies that a
// workflow_name step without the config key returns an error.
func TestDaemonExecutor_WorkflowStep_MissingWorkflowName(t *testing.T) {
	wf := buildHostWFForTest("main")

	de := NewDaemonExecutor(DaemonExecutorConfig{
		ProjectDir: t.TempDir(),
		AttemptID:  "att1",
		AllWFs:     map[string]*domain.Workflow{"main": wf},
	})

	step := &domain.Step{
		Name:    "dispatch",
		Type:    domain.StepTypeWorkflow,
		Results: []string{"success", "fail"},
		Config:  map[string]string{}, // no workflow_name
	}

	ctx := engine.WithWorkflow(context.Background(), wf)
	_, err := de.Execute(ctx, step)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "workflow_name")
}

// TestDaemonExecutor_WorkflowStep_NotFound verifies that a workflow_name step
// that references an unknown workflow returns an error.
func TestDaemonExecutor_WorkflowStep_NotFound(t *testing.T) {
	wf := buildHostWFForTest("main")

	de := NewDaemonExecutor(DaemonExecutorConfig{
		ProjectDir: t.TempDir(),
		AttemptID:  "att1",
		AllWFs:     map[string]*domain.Workflow{"main": wf},
	})

	step := &domain.Step{
		Name:    "dispatch",
		Type:    domain.StepTypeWorkflow,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"workflow_name": "nonexistent"},
	}

	ctx := engine.WithWorkflow(context.Background(), wf)
	_, err := de.Execute(ctx, step)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nonexistent")
}

// TestDaemonExecutor_WorkflowStepTimeout_DerivesFromChildStepTimeouts
// verifies that WorkflowStepTimeout (engine.WorkflowStepTimeoutResolver)
// sums the target workflow's own step timeouts and adds
// domain.WorkflowStepTimeoutOverhead, instead of the caller having to fall
// back to the engine's flat 30m leaf-step default for the whole dispatch —
// the bug behind manager run zdye-tune, where a 45m sweep + 1h analyze child
// workflow was killed by an unrelated 30m outer cap.
func TestDaemonExecutor_WorkflowStepTimeout_DerivesFromChildStepTimeouts(t *testing.T) {
	subWF := &domain.Workflow{
		Name: "balance-tune",
		Steps: map[string]*domain.Step{
			"sweep":   {Name: "sweep", Type: domain.StepTypeScript, Config: map[string]string{"timeout": "45m"}},
			"analyze": {Name: "analyze", Type: domain.StepTypeAgent, Config: map[string]string{"timeout": "1h"}},
		},
	}

	de := NewDaemonExecutor(DaemonExecutorConfig{
		ProjectDir: t.TempDir(),
		AttemptID:  "att1",
		AllWFs:     map[string]*domain.Workflow{"balance-tune": subWF},
	})

	step := &domain.Step{
		Name:   "tune",
		Type:   domain.StepTypeWorkflow,
		Config: map[string]string{"workflow_name": "balance-tune"},
	}

	d, resolved := de.WorkflowStepTimeout(context.Background(), step)
	require.True(t, resolved)
	assert.Equal(t, 45*time.Minute+time.Hour+domain.WorkflowStepTimeoutOverhead, d)
}

// TestDaemonExecutor_WorkflowStepTimeout_UnknownWorkflowNotResolved verifies
// that a workflow_name step referencing an unknown workflow reports
// unresolved, so the engine falls back to its normal default rather than
// panicking or returning a bogus zero timeout.
func TestDaemonExecutor_WorkflowStepTimeout_UnknownWorkflowNotResolved(t *testing.T) {
	de := NewDaemonExecutor(DaemonExecutorConfig{
		ProjectDir: t.TempDir(),
		AttemptID:  "att1",
		AllWFs:     map[string]*domain.Workflow{},
	})

	step := &domain.Step{
		Name:   "tune",
		Type:   domain.StepTypeWorkflow,
		Config: map[string]string{"workflow_name": "nonexistent"},
	}

	_, resolved := de.WorkflowStepTimeout(context.Background(), step)
	assert.False(t, resolved)
}

// TestDaemonExecutor_WorkflowStep_RunsSubWorkflow verifies that a workflow_name
// step triggers a sub-workflow run using the same DaemonExecutor recursively.
func TestDaemonExecutor_WorkflowStep_RunsSubWorkflow(t *testing.T) {
	tmpDir := t.TempDir()

	// Sub-workflow: a host workflow with one script step.
	subWF := &domain.Workflow{
		Name:     "develop",
		Location: domain.LocationHost,
		Steps: map[string]*domain.Step{
			"build": {
				Name:    "build",
				Type:    domain.StepTypeScript,
				Results: []string{"success", "fail"},
				Config:  map[string]string{"run": "echo built"},
			},
		},
		Wiring: []domain.Wire{
			{From: "build", Result: "success", To: domain.StepDone},
			{From: "build", Result: "fail", To: domain.StepAbort},
		},
		EntryStep: "build",
	}

	allWFs := map[string]*domain.Workflow{
		"develop": subWF,
	}

	// Host executor handles actual script execution.
	hostExec := &host.Executor{
		ProjectDir: tmpDir,
		OutputDir:  tmpDir + "/output",
	}

	de := NewDaemonExecutor(DaemonExecutorConfig{
		HostExec:   hostExec,
		ProjectDir: tmpDir,
		AttemptID:  "att1",
		AllWFs:     allWFs,
	})

	step := &domain.Step{
		Name:    "dispatch",
		Type:    domain.StepTypeWorkflow,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"workflow_name": "develop"},
	}

	// Provide a parent workflow context (the step belongs to a host workflow).
	mainWF := buildHostWFForTest("main")
	ctx := engine.WithWorkflow(context.Background(), mainWF)

	result, err := de.Execute(ctx, step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)
}

// TestDaemonExecutor_WorkflowStep_FailedSubWorkflow verifies that when the
// sub-workflow fails, the step result is "fail".
func TestDaemonExecutor_WorkflowStep_FailedSubWorkflow(t *testing.T) {
	tmpDir := t.TempDir()

	// Sub-workflow: a script that exits non-zero.
	subWF := &domain.Workflow{
		Name:     "develop",
		Location: domain.LocationHost,
		Steps: map[string]*domain.Step{
			"build": {
				Name:    "build",
				Type:    domain.StepTypeScript,
				Results: []string{"success", "fail"},
				Config:  map[string]string{"run": "exit 1"},
			},
		},
		Wiring: []domain.Wire{
			{From: "build", Result: "success", To: domain.StepDone},
			{From: "build", Result: "fail", To: domain.StepAbort},
		},
		EntryStep: "build",
	}

	allWFs := map[string]*domain.Workflow{"develop": subWF}

	hostExec := &host.Executor{
		ProjectDir: tmpDir,
		OutputDir:  tmpDir + "/output",
	}

	de := NewDaemonExecutor(DaemonExecutorConfig{
		HostExec:   hostExec,
		ProjectDir: tmpDir,
		AttemptID:  "att1",
		AllWFs:     allWFs,
	})

	step := &domain.Step{
		Name:    "dispatch",
		Type:    domain.StepTypeWorkflow,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"workflow_name": "develop"},
	}

	mainWF := buildHostWFForTest("main")
	ctx := engine.WithWorkflow(context.Background(), mainWF)

	result, err := de.Execute(ctx, step)
	require.NoError(t, err)
	assert.Equal(t, "fail", result.Result)
}

// TestDaemonExecutor_ContainerStep_NoPool verifies that container steps return
// an error when no pool is configured.
func TestDaemonExecutor_ContainerStep_NoPool(t *testing.T) {
	wf := buildContainerWFForTest("develop")

	de := NewDaemonExecutor(DaemonExecutorConfig{
		ProjectDir: t.TempDir(),
		AttemptID:  "att1",
		Pool:       nil, // no pool
		AllWFs:     map[string]*domain.Workflow{"develop": wf},
	})

	step := wf.Steps["step1"]
	ctx := engine.WithWorkflow(context.Background(), wf)

	_, err := de.Execute(ctx, step)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no container pool")
}

// TestDaemonExecutor_ContainerStep_StartError verifies that a container start
// error is propagated through SessionFor.
func TestDaemonExecutor_ContainerStep_StartError(t *testing.T) {
	rt := &errContainerRuntime{err: fmt.Errorf("docker not available")}
	pool := docker.NewContainerPool(rt)

	wf := buildContainerWFForTest("develop")

	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool:       pool,
		ProjectDir: t.TempDir(),
		AttemptID:  "att-start-err",
		AllWFs:     map[string]*domain.Workflow{"develop": wf},
	})

	step := wf.Steps["step1"]
	ctx := engine.WithWorkflow(context.Background(), wf)

	_, err := de.Execute(ctx, step)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "docker not available")
}

// TestDaemonExecutor_ContainerStep_UsesWorkflowImage verifies that when the
// workflow declares container.image, that image is passed to the container
// runtime instead of the daemon default.
func TestDaemonExecutor_ContainerStep_UsesWorkflowImage(t *testing.T) {
	rt := &recordingContainerRuntime{}
	pool := docker.NewContainerPool(rt)

	wf := buildContainerWFForTest("develop")
	wf.Config = map[string]string{"container.image": "custom-image:v2"}

	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool:       pool,
		ProjectDir: t.TempDir(),
		AttemptID:  "att-wf-img",
		Image:      "daemon-default:latest",
		AllWFs:     map[string]*domain.Workflow{"develop": wf},
	})

	step := wf.Steps["step1"]
	// Pre-cancelled context so SessionFor returns fast after Start is called.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ctx = engine.WithWorkflow(ctx, wf)

	_, err := de.Execute(ctx, step)
	require.Error(t, err)

	require.True(t, rt.startCalled, "container runtime Start should have been called")
	assert.Equal(t, "custom-image:v2", rt.lastConfig.Image,
		"workflow container.image should override the daemon default")
}

// TestDaemonExecutor_ContainerStep_FallsBackToDaemonImage verifies that when
// the workflow does not declare container.image, the daemon default is used.
func TestDaemonExecutor_ContainerStep_FallsBackToDaemonImage(t *testing.T) {
	rt := &recordingContainerRuntime{}
	pool := docker.NewContainerPool(rt)

	wf := buildContainerWFForTest("develop")
	// No container.image in wf.Config — should fall back to daemon default.

	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool:       pool,
		ProjectDir: t.TempDir(),
		AttemptID:  "att-wf-img-fb",
		Image:      "daemon-default:latest",
		AllWFs:     map[string]*domain.Workflow{"develop": wf},
	})

	step := wf.Steps["step1"]
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ctx = engine.WithWorkflow(ctx, wf)

	_, err := de.Execute(ctx, step)
	require.Error(t, err)

	require.True(t, rt.startCalled, "container runtime Start should have been called")
	assert.Equal(t, "daemon-default:latest", rt.lastConfig.Image,
		"daemon default image should be used when workflow has no container.image")
}

// TestDaemonExecutor_ContainerStep_InjectsAgentConfig verifies that the daemon
// bridges workflow-level `container { agent_command = ... }` and `agent_args`
// into per-step config before dispatching to the in-container cloche-agent.
// Without this, the in-container prompt adapter would silently fall back to
// its built-in default of ["claude"], ignoring whatever .cloche files declare.
//
// Step-level overrides must win over the workflow-level defaults.
func TestDaemonExecutor_ContainerStep_InjectsAgentConfig(t *testing.T) {
	rt := &recordingContainerRuntime{}
	pool := docker.NewContainerPool(rt)

	wf := buildContainerWFForTest("develop")
	wf.Config = map[string]string{
		"container.agent_command": "opencode",
		"container.agent_args":    "run --model digitalocean/kimi-k2.6 --dangerously-skip-permissions",
	}

	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool:       pool,
		ProjectDir: t.TempDir(),
		AttemptID:  "att-agent-inject",
		Image:      "daemon-default:latest",
		AllWFs:     map[string]*domain.Workflow{"develop": wf},
	})

	step := wf.Steps["step1"]
	// Pre-cancelled ctx so SessionFor returns fast after Start is called.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ctx = engine.WithWorkflow(ctx, wf)

	_, _ = de.Execute(ctx, step)

	// Injection happens before SessionFor, so the assertion runs regardless of
	// the cancelled-context error path.
	assert.Equal(t, "opencode", step.Config["agent_command"],
		"workflow container.agent_command should propagate to step.Config[agent_command]")
	assert.Equal(t, "run --model digitalocean/kimi-k2.6 --dangerously-skip-permissions", step.Config["agent_args"],
		"workflow container.agent_args should propagate to step.Config[agent_args]")
}

// TestDaemonExecutor_ContainerStep_StepLevelAgentWins verifies that an explicit
// step-level agent_command takes precedence over the container-block default.
func TestDaemonExecutor_ContainerStep_StepLevelAgentWins(t *testing.T) {
	rt := &recordingContainerRuntime{}
	pool := docker.NewContainerPool(rt)

	wf := buildContainerWFForTest("develop")
	wf.Config = map[string]string{
		"container.agent_command": "opencode",
		"container.agent_args":    "run --model some-default",
	}

	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool:       pool,
		ProjectDir: t.TempDir(),
		AttemptID:  "att-agent-step-win",
		Image:      "daemon-default:latest",
		AllWFs:     map[string]*domain.Workflow{"develop": wf},
	})

	step := wf.Steps["step1"]
	step.Config["agent_command"] = "codex"
	step.Config["agent_args"] = "--explicit"

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ctx = engine.WithWorkflow(ctx, wf)

	_, _ = de.Execute(ctx, step)

	assert.Equal(t, "codex", step.Config["agent_command"],
		"step-level agent_command should NOT be overwritten by container-block default")
	assert.Equal(t, "--explicit", step.Config["agent_args"],
		"step-level agent_args should NOT be overwritten by container-block default")
}

// TestDaemonExecutor_ProductionWiring validates the full construction path that
// the daemon uses: daemonExecutorFor → host.Runner.RunNamed → engine. This
// exercises the wiring that unit tests bypass by constructing DaemonExecutor
// directly. The test creates a project with:
//   - a host workflow "main" containing a script step and a workflow_name step
//   - a container workflow "develop" targeted by the workflow_name step
//
// It verifies that:
//  1. daemonExecutorFor sets Image, Pool, and AllWFs correctly
//  2. host script steps execute with correct OutputDir (not project root)
//  3. workflow_name steps route through the DaemonExecutor to the sub-workflow
//  4. container steps in the sub-workflow reach the pool with the correct image
func TestDaemonExecutor_ProductionWiring(t *testing.T) {
	tmpDir := t.TempDir()
	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))

	// Host workflow: script step → workflow_name step dispatching "develop"
	hostCloche := `workflow main {
  host {}

  step setup {
    run     = "echo setup-done"
    results = [success, fail]
  }

  step develop {
    workflow_name = "develop"
    results       = [success, fail]
  }

  setup:success   -> develop
  setup:fail      -> abort
  develop:success -> done
  develop:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	// Container workflow targeted by the workflow_name step
	containerCloche := `workflow develop {
  step build {
    run     = "echo building"
    results = [success, fail]
  }
  build:success -> done
  build:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "develop.cloche"), []byte(containerCloche), 0644))

	// Track what the runtime receives to verify image propagation.
	rt := &recordingContainerRuntime{}
	pool := docker.NewContainerPool(rt)

	srv := &ClocheServer{
		store:           &fakeRunStore{},
		container:       rt,
		pool:            pool,
		defaultImage:    "test-image:latest",
		runIDs:          make(map[string]string),
		containerRun:    make(map[string]string),
		hostCancels:     make(map[string]context.CancelFunc),
		loops:           make(map[string]*host.Loop),
		activityLoggers: make(map[string]*activitylog.Logger),
	}

	// 1. Verify daemonExecutorFor produces a properly configured executor.
	exec := srv.daemonExecutorFor(tmpDir, "task-1", "att-1")
	require.NotNil(t, exec)

	de, ok := exec.(*DaemonExecutor)
	require.True(t, ok, "expected *DaemonExecutor")
	assert.Equal(t, "test-image:latest", de.image, "Image should be set from server default")
	assert.NotNil(t, de.pool, "Pool should be set")
	assert.Contains(t, de.allWFs, "main", "AllWFs should contain host workflow")
	assert.Contains(t, de.allWFs, "develop", "AllWFs should contain container workflow")

	// 2. Run the host workflow through host.Runner (same path as createPhaseLoop).
	//    The "setup" script step should work. The "develop" workflow_name step
	//    should route to the container workflow and attempt to start a container.
	runner := &host.Runner{
		Store:     &fakeRunStore{},
		Executor:  exec,
		TaskID:    "task-1",
		AttemptID: "att-1",
	}

	// Use a short timeout — the container step will block waiting for AgentReady
	// which never comes, but we just need to verify it reaches the pool.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	result, err := runner.RunNamed(ctx, tmpDir, "main")

	// The run will fail because the container step blocks on AgentReady and times
	// out, but that's expected — we're testing wiring, not full container lifecycle.
	// What matters is that:

	// a) The setup script step produced output in the correct directory (not project root).
	assert.NoFileExists(t, filepath.Join(tmpDir, "setup.log"),
		"step output should NOT be written to project root")

	// b) The container runtime was called with the correct image.
	require.True(t, rt.startCalled, "container runtime Start should have been called")
	assert.Equal(t, "test-image:latest", rt.lastConfig.Image,
		"container should be started with the server default image")
	assert.Equal(t, "develop", rt.lastConfig.WorkflowName,
		"container should be started for the 'develop' workflow")
	assert.Equal(t, tmpDir, rt.lastConfig.ProjectDir,
		"container should receive the project directory")
	assert.Equal(t, []string{"cloche-agent"}, rt.lastConfig.Cmd,
		"container should start agent in session mode (no workflow file)")
	assert.Equal(t, "att-1", rt.lastConfig.AttemptID,
		"container should receive the attempt ID")

	// c) The run should have failed (timeout waiting for AgentReady), not errored
	//    with "unsupported step type" or "no container pool".
	if err != nil {
		assert.NotContains(t, err.Error(), "unsupported step type",
			"workflow_name steps should be handled by DaemonExecutor")
		assert.NotContains(t, err.Error(), "no container pool",
			"container pool should be wired")
		assert.NotContains(t, err.Error(), "invalid reference format",
			"image should be set")
	}
	_ = result // result may be nil on context cancellation
}

// TestDaemonExecutorFor_SetsContainerSeedSHA verifies that daemonExecutorFor
// captures the project's current git HEAD into ContainerSeedSHA, so that
// container sub-workflow copies are protected against host steps that check
// out a different branch on the shared project directory mid-run (see
// TestDaemonExecutor_ContainerProjectDir_SurvivesLaterCheckout).
func TestDaemonExecutorFor_SetsContainerSeedSHA(t *testing.T) {
	tmpDir := t.TempDir()
	gitCmd(t, tmpDir, "init")
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "README"), []byte("x"), 0644))
	gitCmd(t, tmpDir, "add", "README")
	gitCmd(t, tmpDir, "commit", "-m", "init")
	headSHA := gitCmd(t, tmpDir, "rev-parse", "HEAD")

	srv := &ClocheServer{
		store:           &fakeRunStore{},
		pool:            docker.NewContainerPool(&recordingContainerRuntime{}),
		defaultImage:    "test-image:latest",
		activityLoggers: make(map[string]*activitylog.Logger),
	}

	exec := srv.daemonExecutorFor(tmpDir, "task-1", "att-1")
	de, ok := exec.(*DaemonExecutor)
	require.True(t, ok)
	assert.Equal(t, headSHA, de.containerSeed.SHA)
}

// TestDaemonExecutorFor_NonGitProject verifies that non-git project
// directories don't break daemonExecutorFor — ContainerSeedSHA stays empty
// and no push seed is built (the runtime then fails the start).
func TestDaemonExecutorFor_NonGitProject(t *testing.T) {
	tmpDir := t.TempDir()

	srv := &ClocheServer{
		store:           &fakeRunStore{},
		pool:            docker.NewContainerPool(&recordingContainerRuntime{}),
		defaultImage:    "test-image:latest",
		activityLoggers: make(map[string]*activitylog.Logger),
	}

	exec := srv.daemonExecutorFor(tmpDir, "task-1", "att-1")
	de, ok := exec.(*DaemonExecutor)
	require.True(t, ok)
	assert.Empty(t, de.containerSeed.SHA)
	sel, err := de.attemptRepoSelection(context.Background())
	require.NoError(t, err)
	assert.Nil(t, de.pushSeedFor(nil, sel))
}

// blockingWait provides a Wait that blocks until Stop signals the container
// exited (or context is cancelled). Embed in fake runtimes; call bwInit(id) in
// Start and bwHalt(id) in Stop so the pool exit-watcher doesn't fire early.
type blockingWait struct {
	bwMu   sync.Mutex
	bwChs  map[string]chan struct{}
	bwOnce map[string]*sync.Once
}

func (b *blockingWait) bwInit(id string) {
	b.bwMu.Lock()
	defer b.bwMu.Unlock()
	if b.bwChs == nil {
		b.bwChs = make(map[string]chan struct{})
		b.bwOnce = make(map[string]*sync.Once)
	}
	b.bwChs[id] = make(chan struct{})
	b.bwOnce[id] = &sync.Once{}
}

func (b *blockingWait) bwHalt(id string) {
	b.bwMu.Lock()
	ch := b.bwChs[id]
	once := b.bwOnce[id]
	b.bwMu.Unlock()
	if ch != nil && once != nil {
		once.Do(func() { close(ch) })
	}
}

func (b *blockingWait) Wait(ctx context.Context, id string) (int, error) {
	b.bwMu.Lock()
	ch, ok := b.bwChs[id]
	b.bwMu.Unlock()
	if !ok {
		<-ctx.Done()
		return -1, ctx.Err()
	}
	select {
	case <-ch:
		return 0, nil
	case <-ctx.Done():
		return -1, ctx.Err()
	}
}

// recordingContainerRuntime records Start calls so tests can verify the image
// and config passed through the production wiring path.
type recordingContainerRuntime struct {
	blockingWait
	startCalled bool
	lastConfig  ports.ContainerConfig
}

func (r *recordingContainerRuntime) Start(_ context.Context, cfg ports.ContainerConfig) (string, error) {
	r.startCalled = true
	r.lastConfig = cfg
	const id = "fake-container-id"
	r.bwInit(id)
	return id, nil
}
func (r *recordingContainerRuntime) Stop(_ context.Context, id string) error {
	r.bwHalt(id)
	return nil
}
func (r *recordingContainerRuntime) AttachOutput(_ context.Context, _ string) (io.ReadCloser, error) {
	return nil, nil
}
func (r *recordingContainerRuntime) CopyFrom(_ context.Context, _, _, _ string) error {
	return nil
}
func (r *recordingContainerRuntime) Logs(_ context.Context, _ string) (string, error) {
	return "", nil
}
func (r *recordingContainerRuntime) Remove(_ context.Context, _ string) error { return nil }
func (r *recordingContainerRuntime) Inspect(_ context.Context, _ string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{}, nil
}
func (r *recordingContainerRuntime) Attach(_ context.Context, _ string) (io.ReadWriteCloser, error) {
	return nil, nil
}

// fakeRunStore is a minimal RunStore that satisfies the interface without
// persisting anything. Used for wiring tests that don't need real storage.
type fakeRunStore struct{}

func (f *fakeRunStore) CreateRun(_ context.Context, _ *domain.Run) error { return nil }
func (f *fakeRunStore) UpdateRun(_ context.Context, _ *domain.Run) error { return nil }
func (f *fakeRunStore) GetRun(_ context.Context, _ string) (*domain.Run, error) {
	return nil, fmt.Errorf("not found")
}
func (f *fakeRunStore) GetRunByAttempt(_ context.Context, _, _ string) (*domain.Run, error) {
	return nil, fmt.Errorf("not found")
}
func (f *fakeRunStore) DeleteRun(_ context.Context, _ string) error { return nil }
func (f *fakeRunStore) ListRuns(_ context.Context, _ time.Time) ([]*domain.Run, error) {
	return nil, nil
}
func (f *fakeRunStore) ListRunsByProject(_ context.Context, _ string, _ time.Time) ([]*domain.Run, error) {
	return nil, nil
}
func (f *fakeRunStore) ListActiveRunsByProject(_ context.Context, _ string) ([]*domain.Run, error) {
	return nil, nil
}
func (f *fakeRunStore) ListRecentRunsByProject(_ context.Context, _ string, _ int) ([]*domain.Run, error) {
	return nil, nil
}
func (f *fakeRunStore) CountActiveRunsByProject(_ context.Context, _ string, _ bool) (int, error) {
	return 0, nil
}
func (f *fakeRunStore) CountWaitingRunsByProject(_ context.Context, _ string, _ bool) (int, error) {
	return 0, nil
}
func (f *fakeRunStore) ListRunsFiltered(_ context.Context, _ domain.RunListFilter) ([]*domain.Run, error) {
	return nil, nil
}
func (f *fakeRunStore) ListDoneRunsByProject(_ context.Context, _ string, _ time.Time, _ int) ([]*domain.Run, error) {
	return nil, nil
}
func (f *fakeRunStore) ListProjects(_ context.Context) ([]string, error) { return nil, nil }
func (f *fakeRunStore) ListChildRuns(_ context.Context, _ string) ([]*domain.Run, error) {
	return nil, nil
}
func (f *fakeRunStore) QueryUsage(_ context.Context, _ ports.UsageQuery) ([]domain.UsageSummary, error) {
	return nil, nil
}
func (f *fakeRunStore) SetContextKey(_ context.Context, _, _, _, _, _ string) error { return nil }
func (f *fakeRunStore) GetContextKey(_ context.Context, _, _, _, _ string) (string, bool, error) {
	return "", false, nil
}
func (f *fakeRunStore) ListContextKeys(_ context.Context, _, _, _ string) ([]string, error) {
	return nil, nil
}
func (f *fakeRunStore) DeleteContextKeys(_ context.Context, _, _ string) error { return nil }
func (f *fakeRunStore) NextAttemptID(context.Context) (string, error) {
	return domain.GenerateAttemptID(), nil
}

func (f *fakeRunStore) SaveAttempt(_ context.Context, _ *domain.Attempt) error { return nil }
func (f *fakeRunStore) GetAttempt(_ context.Context, _ string) (*domain.Attempt, error) {
	return nil, ports.ErrAttemptNotFound
}
func (f *fakeRunStore) ListAttempts(_ context.Context, _ string) ([]*domain.Attempt, error) {
	return nil, nil
}
func (f *fakeRunStore) FailStaleAttempts(_ context.Context) (int64, error) { return 0, nil }

// errContainerRuntime always fails on Start.
type errContainerRuntime struct{ err error }

func (e *errContainerRuntime) Start(_ context.Context, _ ports.ContainerConfig) (string, error) {
	return "", e.err
}
func (e *errContainerRuntime) Stop(_ context.Context, _ string) error { return nil }
func (e *errContainerRuntime) AttachOutput(_ context.Context, _ string) (io.ReadCloser, error) {
	return nil, nil
}
func (e *errContainerRuntime) Wait(_ context.Context, _ string) (int, error)    { return 0, nil }
func (e *errContainerRuntime) CopyFrom(_ context.Context, _, _, _ string) error { return nil }
func (e *errContainerRuntime) Logs(_ context.Context, _ string) (string, error) { return "", nil }
func (e *errContainerRuntime) Remove(_ context.Context, _ string) error         { return nil }
func (e *errContainerRuntime) Inspect(_ context.Context, _ string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{}, nil
}
func (e *errContainerRuntime) Attach(_ context.Context, _ string) (io.ReadWriteCloser, error) {
	return nil, nil
}

// copyTrackingRuntime records CopyFrom calls so tests can verify log extraction.
type copyTrackingRuntime struct {
	blockingWait
	mu          sync.Mutex
	copyFromSrc []string
	containerID string
}

func (r *copyTrackingRuntime) Start(_ context.Context, _ ports.ContainerConfig) (string, error) {
	r.containerID = "track-container-1"
	r.bwInit(r.containerID)
	return r.containerID, nil
}
func (r *copyTrackingRuntime) Stop(_ context.Context, id string) error {
	r.bwHalt(id)
	return nil
}
func (r *copyTrackingRuntime) AttachOutput(_ context.Context, _ string) (io.ReadCloser, error) {
	return nil, nil
}
func (r *copyTrackingRuntime) CopyFrom(_ context.Context, _, src, _ string) error {
	r.mu.Lock()
	r.copyFromSrc = append(r.copyFromSrc, src)
	r.mu.Unlock()
	return nil
}
func (r *copyTrackingRuntime) Logs(_ context.Context, _ string) (string, error) { return "", nil }
func (r *copyTrackingRuntime) Remove(_ context.Context, _ string) error         { return nil }
func (r *copyTrackingRuntime) Inspect(_ context.Context, _ string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{}, nil
}
func (r *copyTrackingRuntime) Attach(_ context.Context, _ string) (io.ReadWriteCloser, error) {
	return nil, nil
}

func (r *copyTrackingRuntime) copiedFrom() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make([]string, len(r.copyFromSrc))
	copy(result, r.copyFromSrc)
	return result
}

// TestDaemonExecutor_WorkflowStep_ExtractsLogsOnContextError verifies that
// when eng.Run returns an error (e.g. context timeout), container logs are
// extracted from any session that was already established before the failure.
// This prevents logs from being lost when a container sub-workflow times out.
func TestDaemonExecutor_WorkflowStep_ExtractsLogsOnContextError(t *testing.T) {
	tmpDir := t.TempDir()

	containerWF := buildContainerWFForTest("develop")
	allWFs := map[string]*domain.Workflow{"develop": containerWF}

	rt := &copyTrackingRuntime{}
	pool := docker.NewContainerPool(rt)

	// Pre-establish a container session to simulate a container that was
	// already running when the context timed out. The pool key matches what
	// DaemonExecutor constructs for the workflow's (default) image.
	poolKey := containerPoolKey("att-timeout", containerWF.ContainerID(), "default")
	go func() {
		time.Sleep(20 * time.Millisecond)
		pool.NotifyReady(rt.containerID)
	}()
	_, err := pool.SessionFor(context.Background(), poolKey, ports.ContainerConfig{Image: "img"})
	require.NoError(t, err, "pre-establishing session should succeed")

	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool:       pool,
		ProjectDir: tmpDir,
		TaskID:     "task-timeout",
		AttemptID:  "att-timeout",
		AllWFs:     allWFs,
	})

	step := &domain.Step{
		Name:    "develop",
		Type:    domain.StepTypeWorkflow,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"workflow_name": "develop"},
	}

	mainWF := buildHostWFForTest("main")
	// Use an already-cancelled context to simulate a timeout forcing eng.Run to fail.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result, execErr := de.Execute(engine.WithWorkflow(ctx, mainWF), step)
	require.NoError(t, execErr)
	assert.Equal(t, "fail", result.Result)

	// The CopyFrom path for container log extraction should have been called.
	copied := rt.copiedFrom()
	assert.NotEmpty(t, copied, "extractContainerLogs should have called CopyFrom even on context error")
}

// TestDaemonExecutor_WorkflowStep_DeadlineExceeded_ReturnsTimeoutWire verifies
// that when the dispatch step's own context deadline (not an unrelated
// cancellation) fires while the sub-workflow is still running, the step
// result is "timeout" rather than "fail" — so a workflow authoring a
// `dispatch:timeout -> ...` wire can distinguish it from a genuine child
// workflow failure, instead of both looking identical (cloche manager run
// zdye-tune).
func TestDaemonExecutor_WorkflowStep_DeadlineExceeded_ReturnsTimeoutWire(t *testing.T) {
	tmpDir := t.TempDir()

	subWF := &domain.Workflow{
		Name:     "develop",
		Location: domain.LocationHost,
		Steps: map[string]*domain.Step{
			"build": {
				Name:    "build",
				Type:    domain.StepTypeScript,
				Results: []string{"success", "fail", "timeout"},
				// "exec" replaces the shell process image in place (rather than
				// forking a child), so killing the process on ctx cancellation
				// takes effect immediately instead of leaving an orphaned sleep
				// holding the output pipe open until it exits on its own.
				Config: map[string]string{"run": "exec sleep 5"},
			},
		},
		Wiring: []domain.Wire{
			{From: "build", Result: "success", To: domain.StepDone},
			{From: "build", Result: "fail", To: domain.StepAbort},
			{From: "build", Result: "timeout", To: domain.StepAbort},
		},
		EntryStep: "build",
	}

	hostExec := &host.Executor{
		ProjectDir: tmpDir,
		OutputDir:  tmpDir + "/output",
	}

	de := NewDaemonExecutor(DaemonExecutorConfig{
		HostExec:   hostExec,
		ProjectDir: tmpDir,
		AttemptID:  "att1",
		AllWFs:     map[string]*domain.Workflow{"develop": subWF},
	})

	step := &domain.Step{
		Name:    "dispatch",
		Type:    domain.StepTypeWorkflow,
		Results: []string{"success", "fail", "timeout"},
		Config:  map[string]string{"workflow_name": "develop"},
	}

	mainWF := buildHostWFForTest("main")
	ctx, cancel := context.WithTimeout(engine.WithWorkflow(context.Background(), mainWF), 30*time.Millisecond)
	defer cancel()

	result, err := de.Execute(ctx, step)
	require.NoError(t, err)
	assert.Equal(t, "timeout", result.Result)
}

// TestDaemonExecutor_WorkflowStep_PreCreatesWorktree verifies that the first
// sub-workflow invocation for a given pool key pre-creates an extract worktree
// and writes child_branch to the KV store, and that a second invocation for
// the same pool key reuses it instead of creating another.
func TestDaemonExecutor_WorkflowStep_PreCreatesWorktree(t *testing.T) {
	tmpDir := t.TempDir()

	// Minimal git repo so gitHEAD(projectDir) returns a real SHA. Without this
	// the pre-create path bails out and the hook is never called.
	runGit := func(args ...string) {
		t.Helper()
		cmd := execCommand("git", args...)
		cmd.Dir = tmpDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@test")
	runGit("config", "user.name", "test")
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "README"), []byte("x"), 0644))
	runGit("add", "README")
	runGit("commit", "-m", "init")

	containerWF := buildContainerWFForTest("develop")
	allWFs := map[string]*domain.Workflow{"develop": containerWF}

	rt := &copyTrackingRuntime{}
	pool := docker.NewContainerPool(rt)

	// Stub both docker hooks so the test doesn't touch real git/docker.
	prepareCalls := 0
	origPrepare := prepareExtractWorktreeFn
	prepareExtractWorktreeFn = func(_ context.Context, opts docker.PrepareOptions) (docker.ExtractWorktree, error) {
		prepareCalls++
		return docker.ExtractWorktree{Branch: opts.Branch}, nil
	}
	t.Cleanup(func() { prepareExtractWorktreeFn = origPrepare })

	origExtract := extractResultsFn
	extractResultsFn = func(_ context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error) {
		return docker.ExtractResult{Branch: opts.Branch}, nil
	}
	t.Cleanup(func() { extractResultsFn = origExtract })

	store := &recordingRunStore{ctxKeys: map[string]string{}}

	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool:       pool,
		Store:      store,
		ProjectDir: tmpDir,
		TaskID:     "task-pre",
		AttemptID:  "att-pre",
		AllWFs:     allWFs,
	})

	step := &domain.Step{
		Name:    "develop",
		Type:    domain.StepTypeWorkflow,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"workflow_name": "develop"},
	}

	mainWF := buildHostWFForTest("main")
	// Use cancelled ctx so eng.Run fails fast — we're only verifying the
	// pre-create side effect, which happens BEFORE eng.Run.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := de.Execute(engine.WithWorkflow(ctx, mainWF), step)
	require.NoError(t, err)

	// Expectation: prepare called once; KV got child_branch; worktree map populated.
	// Legacy single-tree mode (no [[repositories]] in tmpDir's .cloche/config.toml)
	// produces a single-element slice with an unnamed repo and writes the bare
	// child_branch key for back-compat.
	assert.Equal(t, 1, prepareCalls, "first invocation should call prepare once")
	prepared, exists := de.worktrees[de.workspaceSlot(containerWF.ContainerID())]
	require.True(t, exists, "worktree should be tracked for the container id")
	require.Len(t, prepared, 1, "legacy single-tree mode should produce one worktree")
	expectedBranch := "cloche/att-pre-" + containerWF.ContainerID()
	assert.Equal(t, expectedBranch, prepared[0].Worktree.Branch)
	assert.Equal(t, expectedBranch, store.ctxKeys["child_branch"])

	// Second invocation for the same container id must NOT re-prepare.
	_, err = de.Execute(engine.WithWorkflow(ctx, mainWF), step)
	require.NoError(t, err)
	assert.Equal(t, 1, prepareCalls, "second invocation must reuse the existing worktree")
}

// TestDaemonExecutor_PrepareExtractWorktrees_RecordsBaseSHA verifies that the
// SHA each worktree was branched from is recorded for extraction to reuse.
// HEAD moves while the container runs (a host workflow committing
// mid-run); the container's copy doesn't have those commits, so re-resolving
// the base at extraction time makes `git log <base>..HEAD` fail inside the
// container and the extracted commit loses the agent's commit messages.
func TestDaemonExecutor_PrepareExtractWorktrees_RecordsBaseSHA(t *testing.T) {
	tmpDir := t.TempDir()
	initGitRepo(t, tmpDir)
	startSHA := gitHEAD(tmpDir)

	origPrepare := prepareExtractWorktreeFn
	prepareExtractWorktreeFn = func(_ context.Context, opts docker.PrepareOptions) (docker.ExtractWorktree, error) {
		return docker.ExtractWorktree{Branch: opts.Branch}, nil
	}
	t.Cleanup(func() { prepareExtractWorktreeFn = origPrepare })

	containerWF := buildContainerWFForTest("develop")
	de := NewDaemonExecutor(DaemonExecutorConfig{
		Store:      &recordingRunStore{ctxKeys: map[string]string{}},
		ProjectDir: tmpDir,
		TaskID:     "task-base",
		AttemptID:  "att-base",
		AllWFs:     map[string]*domain.Workflow{"develop": containerWF},
	})

	poolKey := containerPoolKey("att-base", containerWF.ContainerID(), "default")
	require.NoError(t, de.prepareExtractWorktrees(context.Background(), poolKey, containerWF))

	// Move HEAD after the worktree is prepared, as a concurrent host commit would.
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "later"), []byte("y"), 0644))
	gitCmd(t, tmpDir, "add", "later")
	gitCmd(t, tmpDir, "commit", "-m", "later")
	require.NotEqual(t, startSHA, gitHEAD(tmpDir), "test setup: HEAD should have moved")

	prepared := de.worktrees[poolKey]
	require.Len(t, prepared, 1)
	assert.Equal(t, startSHA, prepared[0].BaseSHA)
}

// recordingRunStore is a minimal RunStore that only supports SetContextKey —
// used to assert which KV keys the executor writes. All other methods are no-ops.
type recordingRunStore struct {
	ports.RunStore
	mu      sync.Mutex
	ctxKeys map[string]string
}

func (s *recordingRunStore) SetContextKey(_ context.Context, _, _, _, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctxKeys[key] = value
	return nil
}

func (s *recordingRunStore) GetContextKey(_ context.Context, _, _, _, key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	val, ok := s.ctxKeys[key]
	return val, ok, nil
}

// execCommand is a thin wrapper so tests don't have to import os/exec at call sites.
func execCommand(name string, args ...string) *osExec.Cmd {
	return osExec.Command(name, args...)
}

// initGitRepo creates a git repo at dir with a single commit so gitHEAD returns a valid SHA.
func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0755))
	git := func(args ...string) {
		t.Helper()
		cmd := execCommand("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s: %s: %v", args, dir, out, err)
		}
	}
	git("init")
	git("config", "user.email", "test@test")
	git("config", "user.name", "test")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README"), []byte("x"), 0644))
	git("add", "README")
	git("commit", "-m", "init")
}

// writeConfigTOML writes a .cloche/config.toml with the given [[repositories]] entries.
// Each entry is a pair of (name, relativePath).
func writeConfigTOML(t *testing.T, projectDir string, repos [][2]string) {
	t.Helper()
	clocheDir := filepath.Join(projectDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	var sb strings.Builder
	for _, r := range repos {
		fmt.Fprintf(&sb, "[[repositories]]\nname = %q\npath = %q\n\n", r[0], r[1])
	}
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(sb.String()), 0644))
}

// TestDaemonExecutor_PrepareExtractWorktrees_MultiRepo verifies that with two
// [[repositories]] entries, prepareExtractWorktrees calls the prepare hook once
// per repo, populates de.worktrees[poolKey] with two entries (in config order),
// and writes child_repos, child_branch:<name>, and child_repo_path:<name> KV keys.
func TestDaemonExecutor_PrepareExtractWorktrees_MultiRepo(t *testing.T) {
	tmpDir := t.TempDir()

	repo1Dir := filepath.Join(tmpDir, "repos", "alpha")
	repo2Dir := filepath.Join(tmpDir, "repos", "beta")
	initGitRepo(t, repo1Dir)
	initGitRepo(t, repo2Dir)

	writeConfigTOML(t, tmpDir, [][2]string{
		{"alpha", "./repos/alpha"},
		{"beta", "./repos/beta"},
	})

	var preparedDirs []string
	origPrepare := prepareExtractWorktreeFn
	prepareExtractWorktreeFn = func(_ context.Context, opts docker.PrepareOptions) (docker.ExtractWorktree, error) {
		preparedDirs = append(preparedDirs, opts.ProjectDir)
		return docker.ExtractWorktree{Branch: opts.Branch}, nil
	}
	t.Cleanup(func() { prepareExtractWorktreeFn = origPrepare })

	store := &recordingRunStore{ctxKeys: map[string]string{}}
	containerWF := buildContainerWFForTest("develop")
	poolKey := containerPoolKey("att-multi", containerWF.ContainerID(), "default")

	de := NewDaemonExecutor(DaemonExecutorConfig{
		Store:      store,
		ProjectDir: tmpDir,
		TaskID:     "task-multi",
		AttemptID:  "att-multi",
		AllWFs:     map[string]*domain.Workflow{"develop": containerWF},
	})

	err := de.prepareExtractWorktrees(context.Background(), poolKey, containerWF)
	require.NoError(t, err)

	assert.Len(t, preparedDirs, 2, "prepare should be called once per repo")

	prepared, exists := de.worktrees[poolKey]
	require.True(t, exists, "worktrees should be tracked for pool key")
	require.Len(t, prepared, 2, "one worktree per repo")
	assert.Equal(t, "alpha", prepared[0].Repo.Name)
	assert.Equal(t, "beta", prepared[1].Repo.Name)

	assert.Equal(t, "alpha,beta", store.ctxKeys["child_repos"])
	assert.NotEmpty(t, store.ctxKeys["child_branch:alpha"])
	assert.NotEmpty(t, store.ctxKeys["child_branch:beta"])
	assert.Equal(t, repo1Dir, store.ctxKeys["child_repo_path:alpha"])
	assert.Equal(t, repo2Dir, store.ctxKeys["child_repo_path:beta"])
	// With two repos, bare child_branch is NOT written.
	_, hasBareBranch := store.ctxKeys["child_branch"]
	assert.False(t, hasBareBranch, "bare child_branch should not be written for multi-repo")
}

// TestDaemonExecutor_PrepareExtractWorktrees_RollbackOnFailure verifies that
// when prepareExtractWorktreeFn succeeds for the first repo but errors for the
// second, prepareExtractWorktrees returns a wrapped error mentioning the failing
// repo name, no worktrees entry is kept for the pool key, and no KV keys are written.
func TestDaemonExecutor_PrepareExtractWorktrees_RollbackOnFailure(t *testing.T) {
	tmpDir := t.TempDir()

	repo1Dir := filepath.Join(tmpDir, "repos", "alpha")
	repo2Dir := filepath.Join(tmpDir, "repos", "beta")
	initGitRepo(t, repo1Dir)
	initGitRepo(t, repo2Dir)

	writeConfigTOML(t, tmpDir, [][2]string{
		{"alpha", "./repos/alpha"},
		{"beta", "./repos/beta"},
	})

	callCount := 0
	origPrepare := prepareExtractWorktreeFn
	prepareExtractWorktreeFn = func(_ context.Context, opts docker.PrepareOptions) (docker.ExtractWorktree, error) {
		callCount++
		if callCount == 1 {
			return docker.ExtractWorktree{Branch: opts.Branch}, nil
		}
		return docker.ExtractWorktree{}, fmt.Errorf("simulated prepare failure for beta")
	}
	t.Cleanup(func() { prepareExtractWorktreeFn = origPrepare })

	store := &recordingRunStore{ctxKeys: map[string]string{}}
	containerWF := buildContainerWFForTest("develop")
	poolKey := containerPoolKey("att-rollback", containerWF.ContainerID(), "default")

	de := NewDaemonExecutor(DaemonExecutorConfig{
		Store:      store,
		ProjectDir: tmpDir,
		TaskID:     "task-rollback",
		AttemptID:  "att-rollback",
		AllWFs:     map[string]*domain.Workflow{"develop": containerWF},
	})

	err := de.prepareExtractWorktrees(context.Background(), poolKey, containerWF)
	require.Error(t, err, "should return error when second prepare fails")
	assert.Contains(t, err.Error(), "beta", "error should mention the failing repo name")

	_, exists := de.worktrees[poolKey]
	assert.False(t, exists, "no worktrees entry should remain after rollback")

	assert.Empty(t, store.ctxKeys, "no KV keys should be written after rollback")
}

// TestDaemonExecutor_PrepareExtractWorktrees_SingleRepoBackCompat verifies that
// with exactly one [[repositories]] entry, writeRepoBranchKV writes both the
// namespaced child_branch:<name> AND the bare child_branch key.
func TestDaemonExecutor_PrepareExtractWorktrees_SingleRepoBackCompat(t *testing.T) {
	tmpDir := t.TempDir()

	repoDir := filepath.Join(tmpDir, "repos", "main")
	initGitRepo(t, repoDir)

	writeConfigTOML(t, tmpDir, [][2]string{
		{"main", "./repos/main"},
	})

	origPrepare := prepareExtractWorktreeFn
	prepareExtractWorktreeFn = func(_ context.Context, opts docker.PrepareOptions) (docker.ExtractWorktree, error) {
		return docker.ExtractWorktree{Branch: opts.Branch}, nil
	}
	t.Cleanup(func() { prepareExtractWorktreeFn = origPrepare })

	store := &recordingRunStore{ctxKeys: map[string]string{}}
	containerWF := buildContainerWFForTest("develop")
	poolKey := containerPoolKey("att-compat", containerWF.ContainerID(), "default")

	de := NewDaemonExecutor(DaemonExecutorConfig{
		Store:      store,
		ProjectDir: tmpDir,
		TaskID:     "task-compat",
		AttemptID:  "att-compat",
		AllWFs:     map[string]*domain.Workflow{"develop": containerWF},
	})

	err := de.prepareExtractWorktrees(context.Background(), poolKey, containerWF)
	require.NoError(t, err)

	namespacedBranch := store.ctxKeys["child_branch:main"]
	require.NotEmpty(t, namespacedBranch, "child_branch:main should be written")
	assert.Equal(t, namespacedBranch, store.ctxKeys["child_branch"],
		"bare child_branch should equal child_branch:main for single-repo back-compat")
}

// TestDaemonExecutor_AggregateHostSubWorkflowLogs verifies that after a host
// sub-workflow runs, aggregateHostSubWorkflowLogs creates a single log file
// named after the workflow step containing all inner step outputs.
func TestDaemonExecutor_AggregateHostSubWorkflowLogs(t *testing.T) {
	tmpDir := t.TempDir()
	logDir := filepath.Join(tmpDir, ".cloche", "logs", "task1", "att1")
	innerDir := filepath.Join(logDir, "finalize")
	require.NoError(t, os.MkdirAll(innerDir, 0755))

	// The inner step logs are in the calling step's directory; a same-named
	// log of the caller is not part of the call.
	require.NoError(t, os.WriteFile(filepath.Join(innerDir, "checkout.log"), []byte("checkout output\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(innerDir, "build.log"), []byte("build output\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(logDir, "build.log"), []byte("caller's build\n"), 0644))

	de := &DaemonExecutor{
		projectDir: tmpDir,
		taskID:     "task1",
		attemptID:  "att1",
	}

	run := &domain.Run{}
	run.RecordStepStart("checkout")
	run.RecordStepComplete("checkout", "success")
	run.RecordStepStart("build")
	run.RecordStepComplete("build", "success")

	de.aggregateHostSubWorkflowLogs("finalize", run)

	// The aggregated file should exist and contain both step outputs.
	data, err := os.ReadFile(filepath.Join(logDir, "finalize.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "checkout output")
	assert.Contains(t, string(data), "build output")
	assert.NotContains(t, string(data), "caller's build")
}

// TestDaemonExecutor_AggregateHostSubWorkflowLogs_SkipsWhenNoTaskID verifies
// that aggregation is a no-op when taskID or attemptID is empty.
func TestDaemonExecutor_AggregateHostSubWorkflowLogs_SkipsWhenNoTaskID(t *testing.T) {
	tmpDir := t.TempDir()

	de := &DaemonExecutor{
		projectDir: tmpDir,
		taskID:     "", // empty → should skip
		attemptID:  "att1",
	}

	run := &domain.Run{}
	run.RecordStepStart("step1")
	run.RecordStepComplete("step1", "success")

	// Should not panic or create any file.
	de.aggregateHostSubWorkflowLogs("outer", run)
	_, err := os.Stat(filepath.Join(tmpDir, "outer.log"))
	assert.True(t, os.IsNotExist(err))
}

// fakeExecutorCaptureStore is a minimal in-memory ports.CaptureStore used to
// verify DaemonExecutor/innerHostStatusHandler persist step captures (and
// their token usage) rather than silently dropping them.
type fakeExecutorCaptureStore struct {
	mu    sync.Mutex
	byRun map[string][]*domain.StepExecution
}

func (f *fakeExecutorCaptureStore) SaveCapture(_ context.Context, runID string, exec *domain.StepExecution) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.byRun == nil {
		f.byRun = make(map[string][]*domain.StepExecution)
	}
	f.byRun[runID] = append(f.byRun[runID], exec)
	return nil
}

func (f *fakeExecutorCaptureStore) GetCaptures(_ context.Context, runID string) ([]*domain.StepExecution, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.byRun[runID], nil
}

// TestInnerHostStatusHandler_PersistsCaptureWithUsage verifies that
// innerHostStatusHandler saves a capture (including token usage) against the
// *outer* host run ID for every inner step of a nested host sub-workflow.
// Before this fix, OnStepComplete only broadcast log lines and never called
// SaveCapture, so token usage for steps inside a host workflow_name/run:
// sub-workflow was silently dropped from GetStatus/GetUsage entirely.
func TestInnerHostStatusHandler_PersistsCaptureWithUsage(t *testing.T) {
	captures := &fakeExecutorCaptureStore{}
	h := &innerHostStatusHandler{
		captures:  captures,
		hostRunID: "outer-host-run",
		outputDir: t.TempDir(),
	}

	step := &domain.Step{Name: "implement", Type: domain.StepTypeAgent}
	h.OnStepStart(nil, step)
	usage := &domain.TokenUsage{InputTokens: 123, OutputTokens: 45, AgentName: "claude"}
	h.OnStepComplete(nil, step, "success", usage)

	saved := captures.byRun["outer-host-run"]
	require.Len(t, saved, 2, "expected a start capture and a complete capture")
	assert.Equal(t, "implement", saved[0].StepName)
	assert.Nil(t, saved[0].Usage)

	assert.Equal(t, "implement", saved[1].StepName)
	assert.Equal(t, "success", saved[1].Result)
	require.NotNil(t, saved[1].Usage)
	assert.Equal(t, int64(123), saved[1].Usage.InputTokens)
	assert.Equal(t, int64(45), saved[1].Usage.OutputTokens)
	assert.Equal(t, "claude", saved[1].Usage.AgentName)
}

// TestDaemonExecutor_WorkflowStep_HostSubWorkflowPersistsCapture is an
// end-to-end check that executeWorkflowStep wires the captures store and
// host run ID into innerHostStatusHandler, so a step inside a nested host
// sub-workflow is recorded against the outer host run (matching how
// top-level host steps are captured), rather than never appearing in
// GetStatus/GetUsage.
func TestDaemonExecutor_WorkflowStep_HostSubWorkflowPersistsCapture(t *testing.T) {
	tmpDir := t.TempDir()

	subWF := &domain.Workflow{
		Name:     "develop",
		Location: domain.LocationHost,
		Steps: map[string]*domain.Step{
			"build": {
				Name:    "build",
				Type:    domain.StepTypeScript,
				Results: []string{"success", "fail"},
				Config:  map[string]string{"run": "echo built"},
			},
		},
		Wiring: []domain.Wire{
			{From: "build", Result: "success", To: domain.StepDone},
			{From: "build", Result: "fail", To: domain.StepAbort},
		},
		EntryStep: "build",
	}

	allWFs := map[string]*domain.Workflow{"develop": subWF}

	hostExec := &host.Executor{
		ProjectDir: tmpDir,
		OutputDir:  tmpDir + "/output",
		HostRunID:  "outer-host-run",
	}

	captures := &fakeExecutorCaptureStore{}

	de := NewDaemonExecutor(DaemonExecutorConfig{
		HostExec:   hostExec,
		Captures:   captures,
		ProjectDir: tmpDir,
		TaskID:     "task1",
		AttemptID:  "att1",
		AllWFs:     allWFs,
	})

	step := &domain.Step{
		Name:    "dispatch",
		Type:    domain.StepTypeWorkflow,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"workflow_name": "develop"},
	}

	mainWF := buildHostWFForTest("main")
	ctx := engine.WithWorkflow(context.Background(), mainWF)

	result, err := de.Execute(ctx, step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	saved := captures.byRun["outer-host-run"]
	require.NotEmpty(t, saved, "expected the inner 'build' step to be captured against the outer host run")
	var completed *domain.StepExecution
	for _, s := range saved {
		if s.StepName == "dispatch:build" && s.Result != "" {
			completed = s
		}
	}
	require.NotNil(t, completed, "expected a completed capture for the inner 'build' step")
	assert.Equal(t, "success", completed.Result)
}

// TestInnerHostStatusHandler_BroadcastsEvents verifies that the
// innerHostStatusHandler publishes step_started, script content, and
// step_completed events to the broadcaster under the given hostRunID.
func TestInnerHostStatusHandler_BroadcastsEvents(t *testing.T) {
	tmpDir := t.TempDir()

	broadcaster := logstream.NewBroadcaster()
	broadcaster.Start("host-run-1")

	// Write a step log file that the handler will read on step completion.
	logDir := filepath.Join(tmpDir, ".cloche", "logs", "task1", "att1")
	require.NoError(t, os.MkdirAll(logDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(logDir, "checkout.log"), []byte("git clone ok\n"), 0644))

	h := &innerHostStatusHandler{
		logBroadcast: broadcaster,
		hostRunID:    "host-run-1",
		outputDir:    logDir,
	}

	sub, _ := broadcaster.SubscribeWithHistory("host-run-1")
	defer broadcaster.Unsubscribe("host-run-1", sub)

	step := &domain.Step{Name: "checkout", Type: domain.StepTypeScript}
	h.OnStepStart(nil, step)
	h.OnStepComplete(nil, step, "success", nil)

	// Collect published lines from channel (non-blocking).
	var lines []logstream.LogLine
	for {
		select {
		case line, ok := <-sub.C:
			if !ok {
				goto done
			}
			lines = append(lines, line)
		default:
			goto done
		}
	}
done:

	require.GreaterOrEqual(t, len(lines), 3, "expected at least 3 lines (start + script + complete)")
	assert.Equal(t, "status", lines[0].Type)
	assert.Contains(t, lines[0].Content, "step_started: checkout")
	assert.Equal(t, "script", lines[1].Type)
	assert.Contains(t, lines[1].Content, "git clone ok")
	assert.Equal(t, "status", lines[2].Type)
	assert.Contains(t, lines[2].Content, "step_completed: checkout -> success")
}

// TestDaemonExecutor_WorkflowStep_NoExtractionWhenNoSession verifies that
// no log extraction is attempted when the container was never started (i.e.
// the context was cancelled before the first container step ran).
func TestDaemonExecutor_WorkflowStep_NoExtractionWhenNoSession(t *testing.T) {
	tmpDir := t.TempDir()

	containerWF := buildContainerWFForTest("develop")
	allWFs := map[string]*domain.Workflow{"develop": containerWF}

	rt := &copyTrackingRuntime{}
	pool := docker.NewContainerPool(rt)

	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool:       pool,
		ProjectDir: tmpDir,
		TaskID:     "task-no-sess",
		AttemptID:  "att-no-sess",
		AllWFs:     allWFs,
	})

	step := &domain.Step{
		Name:    "develop",
		Type:    domain.StepTypeWorkflow,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"workflow_name": "develop"},
	}

	mainWF := buildHostWFForTest("main")
	// Already-cancelled context; no container was started.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result, execErr := de.Execute(engine.WithWorkflow(ctx, mainWF), step)
	require.NoError(t, execErr)
	assert.Equal(t, "fail", result.Result)

	// No session was ever established, so CopyFrom should NOT have been called.
	copied := rt.copiedFrom()
	assert.Empty(t, copied, "CopyFrom must not be called when no container session exists")
}

// gitCmd runs a git command in dir, failing the test on error.
func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := execCommand("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test",
	)
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

// seedFor is the push seed the executor builds for wf under its attempt's repo
// selection.
func seedFor(t *testing.T, de *DaemonExecutor, wf *domain.Workflow) *ports.PushSeed {
	t.Helper()
	sel, err := de.attemptRepoSelection(context.Background())
	require.NoError(t, err)
	return de.pushSeedFor(wf, sel)
}

// With no pinned base (a non-git project, or callers that don't opt in) there is
// nothing to push, and the start fails in the runtime rather than copying the
// live tree.
func TestDaemonExecutor_PushSeedFor_NoSeedSHA(t *testing.T) {
	de := NewDaemonExecutor(DaemonExecutorConfig{ProjectDir: t.TempDir()})
	assert.Nil(t, seedFor(t, de, nil))
}

// TestDaemonExecutor_PushSeedFor_SurvivesLaterCheckout is the regression test
// for the "project copy into sub-workflow containers misses files" bug: a host
// workflow step (e.g. vertical-prepare-design-branch.sh) runs
// `git checkout -B <branch> <base>` directly against the shared project working
// tree before a later step dispatches a container sub-workflow. The seed must
// name the SHA projectDir was at when the executor was built, before any step
// ran, whatever the live tree has checked out by then.
func TestDaemonExecutor_PushSeedFor_SurvivesLaterCheckout(t *testing.T) {
	tmpDir := t.TempDir()
	gitCmd(t, tmpDir, "init")
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "develop.cloche"), []byte("old"), 0644))
	gitCmd(t, tmpDir, "add", "develop.cloche")
	gitCmd(t, tmpDir, "commit", "-m", "commit1")
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "vertical.cloche"), []byte("new"), 0644))
	gitCmd(t, tmpDir, "add", "vertical.cloche")
	gitCmd(t, tmpDir, "commit", "-m", "commit2")
	seedSHA := gitCmd(t, tmpDir, "rev-parse", "HEAD")

	de := NewDaemonExecutor(DaemonExecutorConfig{
		ProjectDir:    tmpDir,
		ContainerSeed: RepoSeed{SHA: seedSHA, Branch: "main"},
	})
	gitCmd(t, tmpDir, "checkout", "-B", "vertical/feat/design", "HEAD~1")
	require.NoFileExists(t, filepath.Join(tmpDir, "vertical.cloche"))

	seed := seedFor(t, de, nil)
	require.NotNil(t, seed)
	assert.Equal(t, seedSHA, seed.BaseSHA, "the pinned base, not what the live tree has now")
	assert.Equal(t, tmpDir, seed.RepoDir)
	assert.Equal(t, "main", seed.Branch)
	// The commit it names still holds the file the checkout removed.
	assert.Contains(t, gitCmd(t, tmpDir, "ls-tree", "--name-only", seed.BaseSHA), "vertical.cloche")
}

// TestDaemonExecutor_ExecuteContainerStep_PushesPinnedBase exercises the full
// Execute path: a container sub-workflow step receives the pre-run base as its
// seed and the live project dir, even after an earlier host step checked
// something else out.
func TestDaemonExecutor_ExecuteContainerStep_PushesPinnedBase(t *testing.T) {
	tmpDir := t.TempDir()
	gitCmd(t, tmpDir, "init")
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "develop.cloche"), []byte("old"), 0644))
	gitCmd(t, tmpDir, "add", "develop.cloche")
	gitCmd(t, tmpDir, "commit", "-m", "commit1")
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "vertical.cloche"), []byte("new"), 0644))
	gitCmd(t, tmpDir, "add", "vertical.cloche")
	gitCmd(t, tmpDir, "commit", "-m", "commit2")
	seedSHA := gitCmd(t, tmpDir, "rev-parse", "HEAD")

	rt := &recordingContainerRuntime{}
	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool:          docker.NewContainerPool(rt),
		ProjectDir:    tmpDir,
		ContainerSeed: RepoSeed{SHA: seedSHA},
		TaskID:        "task-1",
		AttemptID:     "att-1",
		AllWFs:        map[string]*domain.Workflow{"develop": buildContainerWFForTest("develop")},
	})
	gitCmd(t, tmpDir, "checkout", "-B", "vertical/feat/design", "HEAD~1")

	step := &domain.Step{
		Name:    "develop",
		Type:    domain.StepTypeWorkflow,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"workflow_name": "develop"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = de.Execute(engine.WithWorkflow(ctx, buildHostWFForTest("main")), step)

	require.True(t, rt.startCalled)
	require.NotNil(t, rt.lastConfig.SeedPush)
	assert.Equal(t, seedSHA, rt.lastConfig.SeedPush.BaseSHA)
	assert.Equal(t, tmpDir, rt.lastConfig.SeedPush.RepoDir)
	assert.Equal(t, tmpDir, rt.lastConfig.ProjectDir, "the live root, read for overrides and .clocheinclude only")
}

// An attempt's selected repos decide which nested [[repositories]] checkouts are
// pushed, each at its own pinned state and path; an attempt with no list gets
// them all.
func TestDaemonExecutor_PushSeedFor_ScopesReposPerAttempt(t *testing.T) {
	repo, headSHA := initSnapshotTestRepo(t)
	initNestedRepo(t, repo, filepath.Join("repos", "a"))
	initNestedRepo(t, repo, filepath.Join("repos", "b"))
	writeRepoConfig(t, repo, "[[repositories]]\nname = \"a\"\npath = \"./repos/a\"\n\n[[repositories]]\nname = \"b\"\npath = \"./repos/b\"\n")

	seedA := captureRepoSeed(filepath.Join(repo, "repos", "a"))
	children := []ChildRepoSeed{
		{Name: "a", Path: filepath.Join("repos", "a"), Seed: seedA},
		{Name: "b", Path: filepath.Join("repos", "b"), Seed: captureRepoSeed(filepath.Join(repo, "repos", "b"))},
	}
	wf := &domain.Workflow{Name: "develop", Location: domain.LocationContainer}
	store := newAttemptStore(
		&domain.Attempt{ID: "only", Repos: []string{"a"}},
		&domain.Attempt{ID: "all"},
	)
	newExec := func(attemptID string) *DaemonExecutor {
		return NewDaemonExecutor(DaemonExecutorConfig{
			ProjectDir:            repo,
			Store:                 store,
			AttemptID:             attemptID,
			ContainerSeed:         RepoSeed{SHA: headSHA},
			ContainerSeedChildren: children,
			AllWFs:                map[string]*domain.Workflow{"develop": wf},
		})
	}

	only := seedFor(t, newExec("only"), wf)
	require.Len(t, only.Nested, 1, "the attempt selected a; b must not be pushed")
	assert.Equal(t, ports.PushSeedRepo{Path: "repos/a", RepoDir: filepath.Join(repo, "repos", "a"), BaseSHA: seedA.SHA, Branch: seedA.Branch}, only.Nested[0])
	assert.Equal(t, headSHA, only.BaseSHA)

	all := seedFor(t, newExec("all"), wf)
	require.Len(t, all.Nested, 2)
	assert.Equal(t, "repos/a", all.Nested[0].Path)
	assert.Equal(t, "repos/b", all.Nested[1].Path)
}

// A project listing its root repo seeds the root from its pinned base like any
// other; the "." entry is the root repository, not a nested one.
func TestDaemonExecutor_PushSeedFor_RootListedIsNotNested(t *testing.T) {
	repo, headSHA := initSnapshotTestRepo(t)
	initNestedRepo(t, repo, filepath.Join("repos", "a"))
	writeRepoConfig(t, repo, "[[repositories]]\nname = \"root\"\npath = \".\"\n\n[[repositories]]\nname = \"a\"\npath = \"./repos/a\"\n")

	children, err := childRepoSeeds(repo)
	require.NoError(t, err)
	wf := &domain.Workflow{Name: "develop", Location: domain.LocationContainer}
	store := newAttemptStore(
		&domain.Attempt{ID: "subset", Repos: []string{"a"}},
		&domain.Attempt{ID: "with-root", Repos: []string{"root", "a"}},
		&domain.Attempt{ID: "no-list"},
	)
	for _, attemptID := range []string{"subset", "with-root", "no-list"} {
		t.Run(attemptID, func(t *testing.T) {
			de := NewDaemonExecutor(DaemonExecutorConfig{
				ProjectDir:            repo,
				Store:                 store,
				AttemptID:             attemptID,
				ContainerSeed:         RepoSeed{SHA: headSHA},
				ContainerSeedChildren: children,
				AllWFs:                map[string]*domain.Workflow{"develop": wf},
			})
			defer de.Close(true)
			seed := seedFor(t, de, wf)
			assert.Equal(t, headSHA, seed.BaseSHA)
			require.Len(t, seed.Nested, 1)
			assert.Equal(t, "repos/a", seed.Nested[0].Path)
		})
	}
}

// TestDaemonExecutor_RecordTouchedRepositories verifies rule (c) of
// domain.ResolveRunRepositories: a repo a host run's container sub-workflow
// successfully extracted results for must be recorded on the host run, even
// when the attempt selected no repos — the wrapped_cloche bug report's
// motivating case for host workflows that fan out across multiple repos.
func TestDaemonExecutor_RecordTouchedRepositories(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	ctx := context.Background()
	hostRun := domain.NewRun("host-run-1", "main")
	require.NoError(t, store.CreateRun(ctx, hostRun))

	de := &DaemonExecutor{store: store}
	de.recordTouchedRepositories(ctx, "host-run-1", []string{"backend"})

	got, err := store.GetRun(ctx, "host-run-1")
	require.NoError(t, err)
	assert.Equal(t, []string{"backend"}, got.Repositories)

	// A later extraction touching a different repo accumulates.
	de.recordTouchedRepositories(ctx, "host-run-1", []string{"frontend"})
	got, err = store.GetRun(ctx, "host-run-1")
	require.NoError(t, err)
	assert.Equal(t, []string{"backend", "frontend"}, got.Repositories)

	// Re-recording an already-touched repo is a no-op (still deduped).
	de.recordTouchedRepositories(ctx, "host-run-1", []string{"backend"})
	got, err = store.GetRun(ctx, "host-run-1")
	require.NoError(t, err)
	assert.Equal(t, []string{"backend", "frontend"}, got.Repositories)
}

// TestDaemonExecutor_WorkflowStep_StepBindRedirectsSlot verifies that a
// step-scoped bind decides which workflow a slot dispatches to: the slot
// "review" exists as a project workflow, but the bind points elsewhere.
func TestDaemonExecutor_WorkflowStep_StepBindRedirectsSlot(t *testing.T) {
	wf := buildHostWFForTest("main")
	de := NewDaemonExecutor(DaemonExecutorConfig{
		ProjectDir: t.TempDir(),
		AttemptID:  "att1",
		AllWFs: map[string]*domain.Workflow{
			"main":   wf,
			"review": buildHostWFForTest("review"),
		},
	})

	step := &domain.Step{
		Name:   "dispatch",
		Type:   domain.StepTypeWorkflow,
		Config: map[string]string{"workflow_name": "review"},
		Binds:  []domain.Bind{{Slot: "review", Target: "ghost"}},
	}
	ctx := engine.WithWorkflow(context.Background(), wf)
	_, err := de.Execute(ctx, step)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ghost")
}

// moduleCallFixture builds a host executor whose "main" workflow can call the
// module workflow "check" (module "mod", rooted in a temp dir).
func moduleCallFixture(t *testing.T, contract *domain.Contract, script string) (*DaemonExecutor, *sqlite.Store, string, string) {
	t.Helper()
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })

	projectDir := t.TempDir()
	modDir := filepath.Join(projectDir, ".cloche", "modules", "mod")
	require.NoError(t, os.MkdirAll(modDir, 0o755))
	outFile := filepath.Join(t.TempDir(), "env.txt")

	child := buildHostWFForTest("check")
	child.Module = "mod"
	child.Contract = contract
	child.Steps["step1"].Config["run"] = strings.ReplaceAll(script, "$OUT", outFile)

	reg := &module.Registry{Modules: map[string]*module.Module{
		"mod": {
			Manifest:  module.Manifest{Name: "mod", Exports: []string{"check"}},
			Dir:       modDir,
			Workflows: map[string]*domain.Workflow{"check": child},
		},
	}, Root: []domain.Bind{{Slot: "check", Target: "mod"}}}

	hostExec := &host.Executor{
		ProjectDir: projectDir, Store: store, TaskID: "t1", AttemptID: "att1", HostRunID: "r1",
		OutputDir: t.TempDir(), WorkflowName: "main",
	}
	de := NewDaemonExecutor(DaemonExecutorConfig{
		ProjectDir: projectDir, AttemptID: "att1", TaskID: "t1", Store: store, HostExec: hostExec,
		AllWFs:  map[string]*domain.Workflow{"main": buildHostWFForTest("main")},
		Modules: reg,
	})
	return de, store, modDir, outFile
}

func TestDaemonExecutor_ModuleCall_WithSeedsKVEnvAndModuleDir(t *testing.T) {
	// A bound bare name and a direct reference are handled alike.
	for _, ref := range []string{"check", "mod::check"} {
		t.Run(ref, func(t *testing.T) { testModuleCallWith(t, ref) })
	}
}

func testModuleCallWith(t *testing.T, ref string) {
	de, store, modDir, outFile := moduleCallFixture(t,
		&domain.Contract{KV: []string{"task_id2"}, Env: []string{"MODEL"}, Out: []string{"review_path"}},
		`echo "$CLOCHE_MODULE_DIR $MODEL" > $OUT`)
	ctx := context.Background()
	require.NoError(t, store.SetContextKey(ctx, "t1", "att1", "r1", "ticket", "T-1"))
	require.NoError(t, store.SetContextKey(ctx, "t1", "att1", "r1", "review_path", "/tmp/r"))

	step := &domain.Step{
		Name: "review", Type: domain.StepTypeWorkflow,
		Config: map[string]string{"workflow_name": ref},
		With: []domain.WithEntry{
			{Key: "task_id2", Source: domain.WithKV, Value: "ticket"},
			{Key: "MODEL", Env: true, Source: domain.WithLiteral, Value: "opus"},
			{Key: "feedback_path", Source: domain.WithOut, Value: "review_path"},
		},
	}
	main := buildHostWFForTest("main")
	res, err := de.Execute(engine.WithWorkflow(ctx, main), step)
	require.NoError(t, err)
	assert.Equal(t, "success", res.Result)

	got, err := os.ReadFile(outFile)
	require.NoError(t, err)
	assert.Equal(t, modDir+" opus\n", string(got))

	v, ok, _ := store.GetContextKey(ctx, "t1", "att1", "r1", "task_id2")
	assert.True(t, ok)
	assert.Equal(t, "T-1", v)
	v, _, _ = store.GetContextKey(ctx, "t1", "att1", "r1", "feedback_path")
	assert.Equal(t, "/tmp/r", v)
}

// A "m::w" step records the module workflow's inner steps on the calling run,
// and its child run id carries the workflow name alone.
func TestDaemonExecutor_ModuleCall_RecordsInnerStepsOnCaller(t *testing.T) {
	de, _, _, _ := moduleCallFixture(t, nil, `echo mref-ran`)
	var logged strings.Builder
	prev := log.Writer()
	log.SetOutput(io.MultiWriter(prev, &logged))
	defer log.SetOutput(prev)
	captures := &fakeExecutorCaptureStore{}
	de.captures = captures

	step := &domain.Step{Name: "ask", Type: domain.StepTypeWorkflow, Config: map[string]string{"workflow_name": "mod::check"}}
	res, err := de.Execute(engine.WithWorkflow(context.Background(), buildHostWFForTest("main")), step)
	require.NoError(t, err)
	assert.Equal(t, "success", res.Result)

	var recorded bool
	for _, s := range captures.byRun["r1"] {
		recorded = recorded || (s.StepName == "ask:step1" && s.Result == "success")
	}
	assert.True(t, recorded, "inner step recorded on the calling run")

	// The daemon log is where the child run id shows for a host sub-workflow.
	want := "(childRunID=" + domain.GenerateRunID("check", "att1") + ")"
	assert.Contains(t, logged.String(), want)
}

func TestDaemonExecutor_ModuleCall_MissingInputFailsBeforeStart(t *testing.T) {
	de, store, _, outFile := moduleCallFixture(t,
		&domain.Contract{KV: []string{"child_branch"}, Env: []string{"CLOCHE_TEST_UNSET_ENV"}},
		`echo started > $OUT`)
	step := &domain.Step{Name: "review", Type: domain.StepTypeWorkflow, Config: map[string]string{"workflow_name": "check"}}
	res, err := de.Execute(engine.WithWorkflow(context.Background(), buildHostWFForTest("main")), step)
	require.NoError(t, err)
	assert.Equal(t, "fail", res.Result)
	assert.NoFileExists(t, outFile, "child must not start")

	msg, _, _ := store.GetContextKey(context.Background(), "t1", "att1", "r1", "contract_error")
	assert.Contains(t, msg, "contract: check requires kv:child_branch (not set)")
	assert.Contains(t, msg, "contract: check requires env:CLOCHE_TEST_UNSET_ENV (not set)")
}

func TestDaemonExecutor_ModuleCall_MissingOutputFailsStep(t *testing.T) {
	de, store, _, _ := moduleCallFixture(t, &domain.Contract{Out: []string{"review_path"}}, `true`)
	step := &domain.Step{Name: "review", Type: domain.StepTypeWorkflow, Config: map[string]string{"workflow_name": "check"}}
	res, err := de.Execute(engine.WithWorkflow(context.Background(), buildHostWFForTest("main")), step)
	require.NoError(t, err)
	assert.Equal(t, "fail", res.Result)
	msg, _, _ := store.GetContextKey(context.Background(), "t1", "att1", "r1", "contract_error")
	assert.Contains(t, msg, "out:review_path")
}

type fixedAttemptIDStore struct {
	*fakeRunStore
}

func (fixedAttemptIDStore) NextAttemptID(context.Context) (string, error) { return "zz01", nil }

func TestAttemptCreation_UsesStoreAllocatedID(t *testing.T) {
	srv := &ClocheServer{store: fixedAttemptIDStore{&fakeRunStore{}}}
	ctx := context.Background()

	id, err := srv.ensureTaskAndAttempt(ctx, "", "title", "/p", "", nil)
	require.NoError(t, err)
	assert.Equal(t, "zz01", id)
	resumed, err := srv.createResumeAttempt(ctx, &domain.Run{TaskID: "t", AttemptID: "old1"})
	require.NoError(t, err)
	assert.Equal(t, "zz01", resumed.ID)
}

func TestEnsureTaskAndAttempt_RecordsRepos(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	srv := &ClocheServer{store: store, taskStore: store}
	ctx := context.Background()

	id, err := srv.ensureTaskAndAttempt(ctx, "t1", "title", "/p", "", []string{"pickup"})
	require.NoError(t, err)

	got, err := store.GetAttempt(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, []string{"pickup"}, got.Repos)
}

func TestCreateResumeAttempt_InheritsReposAndBaseBranch(t *testing.T) {
	store := newAttemptStore(&domain.Attempt{ID: "old1", TaskID: "t1", Repos: []string{"pickup", "anarkana"}, BaseBranch: "feature/a"})
	srv := &ClocheServer{store: store}

	attempt, err := srv.createResumeAttempt(context.Background(), &domain.Run{TaskID: "t1", AttemptID: "old1"})
	require.NoError(t, err)

	assert.Equal(t, "feature/a", store.attempts[attempt.ID].BaseBranch)

	assert.Equal(t, []string{"pickup", "anarkana"}, attempt.Repos)
	assert.Equal(t, []string{"pickup", "anarkana"}, store.attempts[attempt.ID].Repos)
}

func (s *recordingRunStore) GetAttempt(_ context.Context, id string) (*domain.Attempt, error) {
	return nil, fmt.Errorf("attempt %q: %w", id, ports.ErrAttemptNotFound)
}

// bindEnvCall runs the fixture's "check" slot through a step carrying stepBind
// (inner scope) over a root bind with rootEnv (outer scope), and returns what
// the module's script wrote.
func bindEnvCall(t *testing.T, contract *domain.Contract, rootEnv, stepEnv map[string]string, with []domain.WithEntry) (string, domain.StepResult) {
	t.Helper()
	de, _, _, outFile := moduleCallFixture(t, contract, `echo "$X" > $OUT`)
	de.modules.Root[0].Env = rootEnv
	step := &domain.Step{
		Name: "review", Type: domain.StepTypeWorkflow,
		Config: map[string]string{"workflow_name": "check"},
		With:   with,
	}
	if stepEnv != nil {
		step.Binds = []domain.Bind{{Slot: "check", Target: "mod", Env: stepEnv}}
	}
	res, err := de.Execute(engine.WithWorkflow(context.Background(), buildHostWFForTest("main")), step)
	require.NoError(t, err)
	got, err := os.ReadFile(outFile)
	require.NoError(t, err)
	return strings.TrimSpace(string(got)), res
}

func TestDaemonExecutor_BindEnvReachesSlotRun(t *testing.T) {
	got, res := bindEnvCall(t, nil, map[string]string{"X": "outer"}, nil, nil)
	assert.Equal(t, "success", res.Result)
	assert.Equal(t, "outer", got)
}

// A "m::w" call receives the env of the module's block in project.cloche, in a
// host module's step environment and in a container module's step config.
func TestDaemonExecutor_ModuleBlockEnvReachesModuleCall(t *testing.T) {
	blocks := []domain.ModuleBlock{{Name: "mod", Env: map[string]string{"X": "block"}}}
	t.Setenv("X", "daemon")

	t.Run("host module", func(t *testing.T) {
		de, _, _, outFile := moduleCallFixture(t, nil, `echo "$X" > $OUT`)
		de.modules.Blocks = blocks
		step := &domain.Step{Name: "ask", Type: domain.StepTypeWorkflow, Config: map[string]string{"workflow_name": "mod::check"}}
		res, err := de.Execute(engine.WithWorkflow(context.Background(), buildHostWFForTest("main")), step)
		require.NoError(t, err)
		assert.Equal(t, "success", res.Result)
		got, err := os.ReadFile(outFile)
		require.NoError(t, err)
		assert.Equal(t, "block", strings.TrimSpace(string(got)))
	})

	t.Run("container module", func(t *testing.T) {
		de, _, _, _ := moduleCallFixture(t, nil, `true`)
		de.modules.Blocks = blocks
		resolved, err := de.resolver().ResolveSlot(nil, "mod::check")
		require.NoError(t, err)
		resolved.Workflow.Location = domain.LocationContainer
		ctx := module.WithEnv(context.Background(), resolved.Env)

		_, clone := de.prepareModuleStep(ctx, &domain.Step{Name: "run", Config: map[string]string{}}, resolved.Workflow)
		assert.Equal(t, "block", clone.Config[module.StepEnvPrefix+"X"])
	})
}

func TestDaemonExecutor_BindEnvPrecedence(t *testing.T) {
	t.Setenv("X", "daemon")
	// Bind beats the daemon environment.
	got, _ := bindEnvCall(t, nil, map[string]string{"X": "outer"}, nil, nil)
	assert.Equal(t, "outer", got)
	// Inner-scope bind beats the outer one.
	got, _ = bindEnvCall(t, nil, map[string]string{"X": "outer"}, map[string]string{"X": "inner"}, nil)
	assert.Equal(t, "inner", got)
	// The step's with block beats every bind.
	got, _ = bindEnvCall(t, nil, map[string]string{"X": "outer"}, map[string]string{"X": "inner"},
		[]domain.WithEntry{{Key: "X", Env: true, Source: domain.WithLiteral, Value: "step"}})
	assert.Equal(t, "step", got)
}

func TestDaemonExecutor_BindEnvSatisfiesContractEnv(t *testing.T) {
	contract := &domain.Contract{Env: []string{"NEEDED_BY_BIND_TEST"}}
	de, _, _, _ := moduleCallFixture(t, contract, `true`)
	step := &domain.Step{Name: "review", Type: domain.StepTypeWorkflow, Config: map[string]string{"workflow_name": "check"}}
	ctx := engine.WithWorkflow(context.Background(), buildHostWFForTest("main"))
	res, err := de.Execute(ctx, step)
	require.NoError(t, err)
	assert.Equal(t, "fail", res.Result, "unset env requirement must fail the call")

	de.modules.Root[0].Env = map[string]string{"NEEDED_BY_BIND_TEST": "1"}
	res, err = de.Execute(ctx, step)
	require.NoError(t, err)
	assert.Equal(t, "success", res.Result)
}

// The result branch of each repo is cut at the commit its containers are seeded
// with: not at a HEAD that moved since, and not at the current_base_branch KV.
// The result is the container's whole tree, so any other parent reverts work.
func TestDaemonExecutor_PrepareExtractWorktrees_CutsAtSeededCommits(t *testing.T) {
	tmpDir := t.TempDir()
	child := filepath.Join(tmpDir, "repos", "lib")
	initGitRepo(t, child)
	writeConfigTOML(t, tmpDir, [][2]string{{"lib", "repos/lib"}})
	initGitRepo(t, tmpDir)
	seeded := gitHEAD(child)

	containerWF := buildContainerWFForTest("develop")
	de := NewDaemonExecutor(DaemonExecutorConfig{
		Store:                 &recordingRunStore{ctxKeys: map[string]string{"current_base_branch": "elsewhere"}},
		ProjectDir:            tmpDir,
		TaskID:                "task-seed",
		AttemptID:             "att-seed",
		AllWFs:                map[string]*domain.Workflow{"develop": containerWF},
		ContainerSeed:         RepoSeed{SHA: gitHEAD(tmpDir)},
		ContainerSeedChildren: []ChildRepoSeed{{Name: "lib", Path: "repos/lib", Seed: RepoSeed{SHA: seeded}}},
	})

	require.NoError(t, os.WriteFile(filepath.Join(child, "later"), []byte("y"), 0644))
	gitCmd(t, child, "add", "later")
	gitCmd(t, child, "commit", "-m", "later")
	gitCmd(t, child, "branch", "elsewhere")

	require.NoError(t, de.prepareExtractWorktrees(context.Background(), "slot", containerWF))

	assert.Equal(t, seeded, gitCmd(t, child, "rev-parse", "cloche/att-seed-_default"))
}

// baseKeyStore fails reads or writes of one context key.
type baseKeyStore struct {
	recordingRunStore
	failRead, failWrite string
}

func (s *baseKeyStore) GetContextKey(ctx context.Context, task, attempt, run, key string) (string, bool, error) {
	if key == s.failRead {
		return "", false, errors.New("disk gone")
	}
	return s.recordingRunStore.GetContextKey(ctx, task, attempt, run, key)
}

func (s *baseKeyStore) SetContextKey(ctx context.Context, task, attempt, run, key, value string) error {
	if key == s.failWrite {
		return errors.New("disk gone")
	}
	return s.recordingRunStore.SetContextKey(ctx, task, attempt, run, key, value)
}

func baseKeyExecutor(t *testing.T, store ports.RunStore, base string) *DaemonExecutor {
	de := NewDaemonExecutor(DaemonExecutorConfig{Store: store, ProjectDir: t.TempDir(), TaskID: "task", AttemptID: "att", BaseBranch: base})
	de.SetHostExecutor(&host.Executor{HostRunID: "att-main"})
	return de
}

func TestDaemonExecutor_PublishRunBaseBranch_SeedsOnlyAbsentScriptKeys(t *testing.T) {
	ctx := context.Background()
	store := &recordingRunStore{ctxKeys: map[string]string{"vertical_base_branch": "by-hand"}}
	de := baseKeyExecutor(t, store, "feature/a")

	require.NoError(t, de.publishRunBaseBranch(ctx))
	assert.Equal(t, "by-hand", store.ctxKeys["vertical_base_branch"])
	assert.Equal(t, "feature/a", store.ctxKeys["current_base_branch"])

	for _, scripted := range []string{"feature/b", ""} {
		store.ctxKeys["current_base_branch"] = scripted
		require.NoError(t, de.publishRunBaseBranch(ctx))
		assert.Equal(t, scripted, store.ctxKeys["current_base_branch"])
	}
}

func TestDaemonExecutor_PublishRunBaseBranch_NoBaseWritesNothing(t *testing.T) {
	store := &recordingRunStore{ctxKeys: map[string]string{}}
	require.NoError(t, baseKeyExecutor(t, store, "").publishRunBaseBranch(context.Background()))
	assert.Empty(t, store.ctxKeys)
}

func TestDaemonExecutor_Execute_ScriptKeyStoreErrorFailsStep(t *testing.T) {
	for _, key := range []string{"vertical_base_branch", "current_base_branch"} {
		for _, store := range []*baseKeyStore{{failRead: key}, {failWrite: key}} {
			store.ctxKeys = map[string]string{}
			_, err := baseKeyExecutor(t, store, "feature/a").Execute(context.Background(), &domain.Step{Name: "s"})
			require.ErrorContains(t, err, key)
			require.ErrorContains(t, err, "disk gone")
		}
	}
}

func (f *fakeRunStore) ClearContainerKept(_ context.Context, _, _ string) error { return nil }

// A module's poll script, like its other host steps, sees the module's own
// directory and the settings of the bind that selected it.
func TestDaemonExecutor_ModulePollScriptSeesModuleDirAndBindSetting(t *testing.T) {
	de, _, modDir, outFile := moduleCallFixture(t, nil, "")
	de.modules.Root[0].Env = map[string]string{"X": "blue"}
	child := de.modules.Modules["mod"].Workflows["check"]
	child.Steps["step1"] = &domain.Step{
		Name: "step1", Type: domain.StepTypePoll, Results: []string{"success"},
		Config: map[string]string{
			"poll":     `echo "$CLOCHE_MODULE_DIR|$X" > ` + outFile + `; echo CLOCHE_RESULT:success`,
			"interval": "1s",
		},
	}
	step := &domain.Step{Name: "review", Type: domain.StepTypeWorkflow, Config: map[string]string{"workflow_name": "check"}}

	res, err := de.Execute(engine.WithWorkflow(context.Background(), buildHostWFForTest("main")), step)
	require.NoError(t, err)
	assert.Equal(t, "success", res.Result)
	got, err := os.ReadFile(outFile)
	require.NoError(t, err)
	assert.Equal(t, modDir+"|blue", strings.TrimSpace(string(got)))
}
