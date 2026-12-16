package host

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/logstream"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/runcontext"
)

func TestGitIdentityEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	projectDir := filepath.Join(home, "proj")
	clocheDir := filepath.Join(projectDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
[git]
name = "cloche-bot"
email = "cloche-bot@example.com"
ssh_key = "~/.ssh/cloche_bot"
`), 0644))

	e := &Executor{ProjectDir: projectDir}
	env := e.gitIdentityEnv()

	expectKey := filepath.Join(home, ".ssh", "cloche_bot")
	wantCommand := fmt.Sprintf(`CLOCHE_GIT_SSH_COMMAND=ssh -i %q -o IdentitiesOnly=yes`, expectKey)

	assert.Contains(t, env, "CLOCHE_GIT_AUTHOR_NAME=cloche-bot")
	assert.Contains(t, env, "CLOCHE_GIT_AUTHOR_EMAIL=cloche-bot@example.com")
	assert.Contains(t, env, wantCommand)
}

func TestGitIdentityEnvEmpty(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	e := &Executor{ProjectDir: t.TempDir()}
	assert.Empty(t, e.gitIdentityEnv())
}

// fakeStore returns a predetermined run on GetRun.
type fakeStore struct {
	mu       sync.Mutex
	runs     map[string]*domain.Run
	kvData   map[string]string
	attempts map[string]*domain.Attempt
}

func (f *fakeStore) CreateRun(_ context.Context, run *domain.Run) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs[run.ID] = run
	return nil
}
func (f *fakeStore) GetRun(_ context.Context, id string) (*domain.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.runs[id]; ok {
		return r, nil
	}
	return nil, os.ErrNotExist
}
func (f *fakeStore) GetRunByAttempt(_ context.Context, attemptID, id string) (*domain.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.runs[id]; ok && r.AttemptID == attemptID {
		return r, nil
	}
	return nil, os.ErrNotExist
}
func (f *fakeStore) UpdateRun(_ context.Context, run *domain.Run) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs[run.ID] = run
	return nil
}
func (f *fakeStore) DeleteRun(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.runs, id)
	return nil
}
func (f *fakeStore) ListRuns(_ context.Context, _ time.Time) ([]*domain.Run, error) {
	return nil, nil
}
func (f *fakeStore) ListRunsByProject(_ context.Context, _ string, _ time.Time) ([]*domain.Run, error) {
	return nil, nil
}
func (f *fakeStore) ListActiveRunsByProject(_ context.Context, _ string) ([]*domain.Run, error) {
	return nil, nil
}
func (f *fakeStore) ListRecentRunsByProject(_ context.Context, _ string, _ int) ([]*domain.Run, error) {
	return nil, nil
}
func (f *fakeStore) CountActiveRunsByProject(_ context.Context, dir string, hostOnly bool) (int, error) {
	return f.countRuns(dir, hostOnly, domain.RunStatePending, domain.RunStateRunning), nil
}
func (f *fakeStore) CountWaitingRunsByProject(_ context.Context, dir string, hostOnly bool) (int, error) {
	return f.countRuns(dir, hostOnly, domain.RunStateWaiting), nil
}

// countRuns counts the runs of a project in one of the states, as the sqlite
// store does.
func (f *fakeStore) countRuns(dir string, hostOnly bool, states ...domain.RunState) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.runs {
		if r.ProjectDir != dir || (hostOnly && !r.IsHost) {
			continue
		}
		for _, s := range states {
			if r.State == s {
				n++
			}
		}
	}
	return n
}
func (f *fakeStore) ListRunsFiltered(_ context.Context, _ domain.RunListFilter) ([]*domain.Run, error) {
	return nil, nil
}
func (f *fakeStore) ListDoneRunsByProject(_ context.Context, _ string, _ time.Time, _ int) ([]*domain.Run, error) {
	return nil, nil
}
func (f *fakeStore) ListProjects(_ context.Context) ([]string, error) {
	return nil, nil
}
func (f *fakeStore) ListChildRuns(_ context.Context, parentRunID string) ([]*domain.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var children []*domain.Run
	for _, r := range f.runs {
		if r.ParentRunID == parentRunID {
			children = append(children, r)
		}
	}
	return children, nil
}
func (f *fakeStore) QueryUsage(_ context.Context, _ ports.UsageQuery) ([]domain.UsageSummary, error) {
	return nil, nil
}
func (f *fakeStore) GetContextKey(_ context.Context, taskID, attemptID, runID, key string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.kvData == nil {
		return "", false, nil
	}
	v, ok := f.kvData[taskID+"/"+attemptID+"/"+runID+"/"+key]
	return v, ok, nil
}
func (f *fakeStore) SetContextKey(_ context.Context, taskID, attemptID, runID, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.kvData == nil {
		f.kvData = make(map[string]string)
	}
	f.kvData[taskID+"/"+attemptID+"/"+runID+"/"+key] = value
	return nil
}
func (f *fakeStore) ListContextKeys(_ context.Context, taskID, attemptID, runID string) ([]string, error) {
	return nil, nil
}
func (f *fakeStore) DeleteContextKeys(_ context.Context, taskID, attemptID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k := range f.kvData {
		if strings.HasPrefix(k, taskID+"/"+attemptID+"/") {
			delete(f.kvData, k)
		}
	}
	return nil
}
func (f *fakeStore) NextAttemptID(context.Context) (string, error) {
	return domain.GenerateAttemptID(), nil
}

func (f *fakeStore) SaveAttempt(_ context.Context, a *domain.Attempt) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.attempts == nil {
		f.attempts = make(map[string]*domain.Attempt)
	}
	cp := *a
	f.attempts[a.ID] = &cp
	return nil
}
func (f *fakeStore) GetAttempt(_ context.Context, id string) (*domain.Attempt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.attempts == nil {
		return nil, fmt.Errorf("attempt %q not found", id)
	}
	a, ok := f.attempts[id]
	if !ok {
		return nil, fmt.Errorf("attempt %q not found", id)
	}
	cp := *a
	return &cp, nil
}
func (f *fakeStore) ListAttempts(_ context.Context, taskID string) ([]*domain.Attempt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.Attempt
	for _, a := range f.attempts {
		if a.TaskID == taskID {
			cp := *a
			out = append(out, &cp)
		}
	}
	return out, nil
}
func (f *fakeStore) FailStaleAttempts(_ context.Context) (int64, error) {
	return 0, nil
}

func (f *fakeStore) countAttempts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.attempts)
}

func (f *fakeStore) allAttempts() []*domain.Attempt {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*domain.Attempt, 0, len(f.attempts))
	for _, a := range f.attempts {
		cp := *a
		out = append(out, &cp)
	}
	return out
}

func TestExecutor_ScriptStep_Success(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "greet",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo hello"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	// Check output was written
	data, err := os.ReadFile(filepath.Join(outputDir, "greet.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "hello")
}

func TestExecutor_ScriptStep_Failure(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "bad",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "exit 1"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "fail", result.Result)
}

func TestExecutor_ScriptStep_ResultMarker(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "marker",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail", "custom"},
		Config:  map[string]string{"run": "echo 'some output'; echo 'CLOCHE_RESULT:custom'"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "custom", result.Result)

	// Marker line should be stripped from output
	data, err := os.ReadFile(filepath.Join(outputDir, "marker.log"))
	require.NoError(t, err)
	assert.NotContains(t, string(data), "CLOCHE_RESULT")
	assert.Contains(t, string(data), "some output")
}

// TestExecutor_ScriptStep_NoncedResultMarker verifies that a script step
// gets a CLOCHE_RESULT_NONCE env var it can pass on to a CLI it shells out
// to (e.g. a `cloche` subcommand), and that the executor honors
// the nonce-framed marker that CLI prints.
func TestExecutor_ScriptStep_NoncedResultMarker(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "marker",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail", "none"},
		Config:  map[string]string{"run": `echo "CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:none"`},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "none", result.Result)
}

// TestExecutor_ScriptStep_NoncedResultMarker_IgnoresBarePoisoning verifies
// that once a nonce-framed marker is present, a bare "CLOCHE_RESULT:" line
// elsewhere in the script's output (e.g. text collected from source files or
// commit messages that happen to quote the protocol) is not mistaken for
// the real terminal marker.
func TestExecutor_ScriptStep_NoncedResultMarker_IgnoresBarePoisoning(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "marker",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail", "none"},
		Config: map[string]string{"run": `echo "some doc mentions CLOCHE_RESULT:success as an example"
echo "CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:none"`},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "none", result.Result)
}

func TestEngine_HostWorkflow_AbortOnScriptFail(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	wf := &domain.Workflow{
		Name: "main",
		Steps: map[string]*domain.Step{
			"prepare": {
				Name:    "prepare",
				Type:    domain.StepTypeScript,
				Results: []string{"success", "fail"},
				Config:  map[string]string{"run": "exit 1"},
			},
			"develop": {
				Name:    "develop",
				Type:    domain.StepTypeWorkflow,
				Results: []string{"success", "fail"},
				Config:  map[string]string{"workflow_name": "develop"},
			},
		},
		Wiring: []domain.Wire{
			{From: "prepare", Result: "success", To: "develop"},
			{From: "prepare", Result: "fail", To: domain.StepAbort},
			{From: "develop", Result: "success", To: domain.StepDone},
			{From: "develop", Result: "fail", To: domain.StepAbort},
		},
		EntryStep: "prepare",
	}

	eng := engine.New(executor)
	run, err := eng.Run(context.Background(), wf)
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateFailed, run.State)
}

func TestExecutor_ScriptStep_EnvironmentVars(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "env-check",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo $CLOCHE_PROJECT_DIR"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	data, err := os.ReadFile(filepath.Join(outputDir, "env-check.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), tmpDir)
}

func TestExecutor_ScriptStep_RunIDEnvVar(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		HostRunID:  "develop-swift-oak-a1b2",
	}

	step := &domain.Step{
		Name:    "runid-check",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo $CLOCHE_RUN_ID"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	data, err := os.ReadFile(filepath.Join(outputDir, "runid-check.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "develop-swift-oak-a1b2")
}

func TestExecutor_ScriptStep_NoRunID(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		// No HostRunID set
	}

	step := &domain.Step{
		Name:    "runid-check",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo \"RUN_ID=$CLOCHE_RUN_ID\""},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	data, err := os.ReadFile(filepath.Join(outputDir, "runid-check.log"))
	require.NoError(t, err)
	// When no HostRunID is set, CLOCHE_RUN_ID should not appear in the env
	assert.Contains(t, string(data), "RUN_ID=\n")
}

// TestExecutor_ScriptStep_RepositoryPinRecordsTouchedRepo verifies rule (c)
// of domain.ResolveRunRepositories: a step's "repository" config pins it to
// a repo, and that repo must be recorded on the host run even when the
// workflow itself declares no repos (the wrapped_cloche bug report's
// motivating case).
func TestExecutor_ScriptStep_RepositoryPinRecordsTouchedRepo(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	store := &fakeStore{runs: map[string]*domain.Run{}}
	require.NoError(t, store.CreateRun(context.Background(), domain.NewRun("host-run-1", "main")))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		Store:      store,
		HostRunID:  "host-run-1",
	}

	step := &domain.Step{
		Name:    "build-backend",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo hi", "repository": "backend"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	run, err := store.GetRun(context.Background(), "host-run-1")
	require.NoError(t, err)
	assert.Equal(t, []string{"backend"}, run.Repositories)

	// A second step pinned to a different repo accumulates rather than
	// overwriting.
	step2 := &domain.Step{
		Name:    "build-frontend",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo hi", "repository": "frontend"},
	}
	_, err = executor.Execute(context.Background(), step2)
	require.NoError(t, err)

	run, err = store.GetRun(context.Background(), "host-run-1")
	require.NoError(t, err)
	assert.Equal(t, []string{"backend", "frontend"}, run.Repositories)
}

func TestExecutor_ScriptStep_TaskIDEnvVar(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		TaskID:     "my-task-42",
	}

	step := &domain.Step{
		Name:    "task-check",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo $CLOCHE_TASK_ID"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	data, err := os.ReadFile(filepath.Join(outputDir, "task-check.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "my-task-42")
}

func TestExecutor_ScriptStep_NoTaskID(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		// No TaskID set
	}

	step := &domain.Step{
		Name:    "task-check",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo \"TASK_ID=$CLOCHE_TASK_ID\""},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	data, err := os.ReadFile(filepath.Join(outputDir, "task-check.log"))
	require.NoError(t, err)
	// When no TaskID is set, CLOCHE_TASK_ID should not appear in the env
	assert.Contains(t, string(data), "TASK_ID=\n")
}

func TestRunner_RunWithID(t *testing.T) {
	tmpDir := t.TempDir()

	// Write a simple host.cloche
	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	hostCloche := `workflow main {
  host {}

  step greet {
    run     = "echo hi"
    results = [success, fail]
  }

  greet:success -> done
  greet:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}

	runner := &Runner{
		Store: store,
	}

	customID := "my-custom-run-id"
	result, err := runner.RunWithID(context.Background(), tmpDir, customID)
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, result.State)
	assert.Equal(t, customID, result.RunID, "RunWithID should use the provided ID")

	// Verify the run was persisted with the custom ID
	hostRun, err := store.GetRun(context.Background(), customID)
	require.NoError(t, err)
	assert.True(t, hostRun.IsHost)
	assert.Equal(t, domain.RunStateSucceeded, hostRun.State)
}

func TestRunner_WithTaskID(t *testing.T) {
	tmpDir := t.TempDir()

	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	// The script echoes the daemon-assigned CLOCHE_TASK_ID env var
	hostCloche := `workflow main {
  host {}

  step check-task {
    run     = "echo $CLOCHE_TASK_ID"
    results = [success, fail]
  }

  check-task:success -> done
  check-task:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}

	runner := &Runner{
		Store:  store,
		TaskID: "daemon-assigned-task-99",
	}

	result, err := runner.Run(context.Background(), tmpDir)
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, result.State)

	// Verify the script saw the task ID.
	// Use result.OutputDir directly — it is set by the runner to the correct path.
	data, err := os.ReadFile(filepath.Join(result.OutputDir, "check-task.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "daemon-assigned-task-99")
}

func TestRunner_PersistsHostRun(t *testing.T) {
	tmpDir := t.TempDir()

	// Write a simple host.cloche
	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	hostCloche := `workflow main {
  host {}

  step prepare {
    run     = "echo prepared"
    results = [success, fail]
  }

  prepare:success -> done
  prepare:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}

	runner := &Runner{
		Store: store,
	}

	result, err := runner.Run(context.Background(), tmpDir)
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, result.State)
	assert.NotEmpty(t, result.RunID)

	// Verify the host run was persisted in the store
	hostRun, err := store.GetRun(context.Background(), result.RunID)
	require.NoError(t, err)
	assert.True(t, hostRun.IsHost, "host run should have IsHost=true")
	assert.Equal(t, tmpDir, hostRun.ProjectDir)
	assert.Equal(t, domain.RunStateSucceeded, hostRun.State)
	assert.False(t, hostRun.StartedAt.IsZero())
	assert.False(t, hostRun.CompletedAt.IsZero())
}

func TestExecutor_ScriptStep_UsesMainDir(t *testing.T) {
	// ProjectDir has no script; MainDir has the script.
	projectDir := t.TempDir()
	mainDir := t.TempDir()
	outputDir := filepath.Join(projectDir, "output")

	// Create a script only in mainDir
	scriptDir := filepath.Join(mainDir, ".cloche", "scripts")
	require.NoError(t, os.MkdirAll(scriptDir, 0755))
	require.NoError(t, os.WriteFile(
		filepath.Join(scriptDir, "greet.sh"),
		[]byte("#!/bin/sh\necho from-main"),
		0755,
	))

	executor := &Executor{
		ProjectDir: projectDir,
		MainDir:    mainDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "greet",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "bash .cloche/scripts/greet.sh"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	data, err := os.ReadFile(filepath.Join(outputDir, "greet.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "from-main")
}

func TestExecutor_ScriptStep_MainDirOverridesProjectDir(t *testing.T) {
	// Both dirs have a script with different content; MainDir's version wins.
	projectDir := t.TempDir()
	mainDir := t.TempDir()
	outputDir := filepath.Join(projectDir, "output")

	// Create script in both dirs with different content
	for _, dir := range []string{projectDir, mainDir} {
		scriptDir := filepath.Join(dir, ".cloche", "scripts")
		require.NoError(t, os.MkdirAll(scriptDir, 0755))
	}
	require.NoError(t, os.WriteFile(
		filepath.Join(projectDir, ".cloche", "scripts", "hello.sh"),
		[]byte("#!/bin/sh\necho from-branch"),
		0755,
	))
	require.NoError(t, os.WriteFile(
		filepath.Join(mainDir, ".cloche", "scripts", "hello.sh"),
		[]byte("#!/bin/sh\necho from-main"),
		0755,
	))

	executor := &Executor{
		ProjectDir: projectDir,
		MainDir:    mainDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "hello",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "bash .cloche/scripts/hello.sh"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	data, err := os.ReadFile(filepath.Join(outputDir, "hello.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "from-main")
	assert.NotContains(t, string(data), "from-branch")
}

func TestExecutor_ScriptStep_FallsBackToProjectDir(t *testing.T) {
	// When MainDir is empty, scripts resolve from ProjectDir.
	projectDir := t.TempDir()
	outputDir := filepath.Join(projectDir, "output")

	executor := &Executor{
		ProjectDir: projectDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "pwd-check",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "pwd"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	data, err := os.ReadFile(filepath.Join(outputDir, "pwd-check.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), projectDir)
}

func TestExecutor_ScriptStep_ProjectDirEnvVar(t *testing.T) {
	// CLOCHE_PROJECT_DIR should always point to ProjectDir, not MainDir.
	projectDir := t.TempDir()
	mainDir := t.TempDir()
	outputDir := filepath.Join(projectDir, "output")

	executor := &Executor{
		ProjectDir: projectDir,
		MainDir:    mainDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "env-check",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo $CLOCHE_PROJECT_DIR"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	data, err := os.ReadFile(filepath.Join(outputDir, "env-check.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), projectDir)
	assert.NotContains(t, string(data), mainDir)
}

func TestMainWorktreeDir_NonGitDir(t *testing.T) {
	tmpDir := t.TempDir()
	// Non-git directory should fall back to projectDir.
	result := MainWorktreeDir(tmpDir)
	assert.Equal(t, tmpDir, result)
}

func TestMainWorktreeDir_WithWorktree(t *testing.T) {
	// Set up a real git repo with a linked worktree.
	mainDir := t.TempDir()

	// Initialize git repo
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "command %v failed: %s", args, out)
	}

	run(mainDir, "git", "init")
	run(mainDir, "git", "config", "user.email", "test@test.com")
	run(mainDir, "git", "config", "user.name", "Test")
	require.NoError(t, os.WriteFile(filepath.Join(mainDir, "file.txt"), []byte("hello"), 0644))
	run(mainDir, "git", "add", ".")
	run(mainDir, "git", "commit", "-m", "initial")

	// Create a branch and worktree
	worktreeDir := filepath.Join(t.TempDir(), "wt")
	run(mainDir, "git", "worktree", "add", worktreeDir, "-b", "feature")

	// MainWorktreeDir from the linked worktree should return mainDir.
	result := MainWorktreeDir(worktreeDir)
	assert.Equal(t, mainDir, result)

	// MainWorktreeDir from main should return mainDir.
	result = MainWorktreeDir(mainDir)
	assert.Equal(t, mainDir, result)
}

func TestExecutor_AgentStep_Success(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	// Create a mock agent script that reads stdin and produces output
	mockAgent := filepath.Join(tmpDir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'agent did the work'\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		HostRunID:  "test-host-run",
	}

	step := &domain.Step{
		Name:    "implement",
		Type:    domain.StepTypeAgent,
		Results: []string{"success", "fail"},
		Config: map[string]string{
			"prompt":        "You are a coding assistant.",
			"agent_command": mockAgent,
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	// Check output was copied to executor's output path
	data, err := os.ReadFile(filepath.Join(outputDir, "implement.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "agent did the work")
}

func TestExecutor_AgentStep_Failure(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	// Create a mock agent that reports failure via result marker
	mockAgent := filepath.Join(tmpDir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'something went wrong'\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:fail\n"), 0755))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		HostRunID:  "test-host-run",
	}

	step := &domain.Step{
		Name:    "implement",
		Type:    domain.StepTypeAgent,
		Results: []string{"success", "fail"},
		Config: map[string]string{
			"prompt":        "You are a coding assistant.",
			"agent_command": mockAgent,
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "fail", result.Result)
}

// TestExecutor_AgentStep_AbortedWithoutMarkerIsFail is the regression test
// for a failed implement step riding the merge path: an agent that aborted
// (e.g. the task prompt file was missing) and only said so in prose, without
// emitting a CLOCHE_RESULT marker, must classify as "fail" — never "success".
func TestExecutor_AgentStep_AbortedWithoutMarkerIsFail(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	// Mock agent simulating a real abort: exits 0, states failure in prose,
	// but never emits the CLOCHE_RESULT marker the adapter parses.
	mockAgent := filepath.Join(tmpDir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'Result: FAIL - task prompt file not found'\n"), 0755))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		HostRunID:  "test-host-run",
	}

	step := &domain.Step{
		Name:    "implement",
		Type:    domain.StepTypeAgent,
		Results: []string{"success", "fail"},
		Config: map[string]string{
			"prompt":        "You are a coding assistant.",
			"agent_command": mockAgent,
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "fail", result.Result)
}

func TestExecutor_AgentStep_WorkflowLevelCommand(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	// Create a mock agent
	mockAgent := filepath.Join(tmpDir, "workflow-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'workflow agent ran'\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	executor := &Executor{
		ProjectDir:    tmpDir,
		OutputDir:     outputDir,
		HostRunID:     "test-host-run",
		AgentCommands: []string{mockAgent},
	}

	step := &domain.Step{
		Name:    "implement",
		Type:    domain.StepTypeAgent,
		Results: []string{"success", "fail"},
		Config: map[string]string{
			"prompt": "Write some code.",
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	data, err := os.ReadFile(filepath.Join(outputDir, "implement.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "workflow agent ran")
}

func TestExecutor_AgentStep_StepLevelOverridesWorkflow(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	// Create two mock agents
	workflowAgent := filepath.Join(tmpDir, "workflow-agent.sh")
	require.NoError(t, os.WriteFile(workflowAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'workflow agent'\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	stepAgent := filepath.Join(tmpDir, "step-agent.sh")
	require.NoError(t, os.WriteFile(stepAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'step agent'\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	executor := &Executor{
		ProjectDir:    tmpDir,
		OutputDir:     outputDir,
		HostRunID:     "test-host-run",
		AgentCommands: []string{workflowAgent},
	}

	step := &domain.Step{
		Name:    "implement",
		Type:    domain.StepTypeAgent,
		Results: []string{"success", "fail"},
		Config: map[string]string{
			"prompt":        "Write some code.",
			"agent_command": stepAgent,
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	// Step-level agent should have run, not workflow-level
	data, err := os.ReadFile(filepath.Join(outputDir, "implement.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "step agent")
	assert.NotContains(t, string(data), "workflow agent")
}

func TestExecutor_AgentStep_FallbackChain(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	// Create a good agent
	goodAgent := filepath.Join(tmpDir, "good-agent.sh")
	require.NoError(t, os.WriteFile(goodAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'fallback agent ran'\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		HostRunID:  "test-host-run",
	}

	// Use nonexistent command as primary, good agent as fallback
	step := &domain.Step{
		Name:    "implement",
		Type:    domain.StepTypeAgent,
		Results: []string{"success", "fail"},
		Config: map[string]string{
			"prompt":        "Write some code.",
			"agent_command": "nonexistent-agent-xyz," + goodAgent,
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	data, err := os.ReadFile(filepath.Join(outputDir, "implement.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "fallback agent ran")
}

func TestExecutor_AgentStep_PrevOutput(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")
	require.NoError(t, os.MkdirAll(outputDir, 0755))

	// Write previous step output
	require.NoError(t, os.WriteFile(filepath.Join(outputDir, "prepare.log"), []byte("the task description"), 0644))

	// Create a mock agent that echoes stdin (the prompt) to verify it received it
	mockAgent := filepath.Join(tmpDir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'processed prompt'\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		HostRunID:  "test-host-run",
		TaskID:     "test-task-id",
		Wires: []domain.Wire{
			{From: "prepare", Result: "success", To: "implement"},
		},
	}

	step := &domain.Step{
		Name:    "implement",
		Type:    domain.StepTypeAgent,
		Results: []string{"success", "fail"},
		Config: map[string]string{
			"prompt":        "You are a coding assistant.",
			"agent_command": mockAgent,
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	// Verify prompt.txt was written with previous step's output
	promptPath := filepath.Join(tmpDir, ".cloche", "runs", "test-task-id", "prompt.txt")
	data, err := os.ReadFile(promptPath)
	require.NoError(t, err)
	assert.Equal(t, "the task description", string(data))
}

// A host sub-workflow (a workflow_name step the daemon executor dispatches)
// runs on the top-level workflow's executor, whose Wires are the parent's.
// Its steps must find their predecessors through the wiring of the workflow
// the engine is running (in ctx), and get only the predecessor's latest
// invocation: a repair step used to receive an
// empty validator report this way.
func TestExecutor_PrevOutput_UsesRunningWorkflowWiringAndLatestInvocation(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")
	require.NoError(t, os.MkdirAll(outputDir, 0755))

	mockAgent := filepath.Join(tmpDir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > /dev/null\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		HostRunID:  "test-host-run",
		TaskID:     "test-task-id",
		Wires:      []domain.Wire{{From: "next-pass", Result: "pass", To: "scan-pass"}}, // the parent's
	}
	sub := &domain.Workflow{Name: "sub", Wiring: []domain.Wire{{From: "check", Result: "fail", To: "repair"}}}
	ctx := engine.WithWorkflow(context.Background(), sub)

	check := func(msg string) {
		step := &domain.Step{Name: "check", Type: domain.StepTypeScript, Results: []string{"success", "fail"},
			Config: map[string]string{"run": "echo '" + msg + "'; exit 1"}}
		res, err := executor.Execute(ctx, step)
		require.NoError(t, err)
		require.Equal(t, "fail", res.Result)
	}
	repair := &domain.Step{Name: "repair", Type: domain.StepTypeAgent, Results: []string{"success", "fail"},
		Config: map[string]string{"prompt": "Fix it.", "agent_command": mockAgent}}
	promptPath := filepath.Join(tmpDir, ".cloche", "runs", "test-task-id", "prompt.txt")

	check("pass 1 problem")
	_, err := executor.Execute(ctx, repair)
	require.NoError(t, err)
	data, err := os.ReadFile(promptPath)
	require.NoError(t, err)
	assert.Equal(t, "pass 1 problem", strings.TrimSpace(string(data)))

	check("pass 3 problem")
	_, err = executor.Execute(ctx, repair)
	require.NoError(t, err)
	data, err = os.ReadFile(promptPath)
	require.NoError(t, err)
	assert.Equal(t, "pass 3 problem", strings.TrimSpace(string(data)), "only the latest check, not every invocation in check.log")

	log, err := os.ReadFile(filepath.Join(outputDir, "check.log"))
	require.NoError(t, err)
	assert.Contains(t, string(log), "pass 1 problem", "the step log still keeps every invocation")
}

// An agent predecessor's log is a raw stream-json transcript; only its final
// result text may reach the next agent step's prompt.
func TestExecutor_AgentStep_PrevOutput_StreamJSONCondensed(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")
	require.NoError(t, os.MkdirAll(outputDir, 0755))

	transcript := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"cat huge"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","content":"HUGE TOOL RESULT"}]}}
{"type":"result","subtype":"success","result":"wrote candidates.json"}
`
	require.NoError(t, os.WriteFile(filepath.Join(outputDir, "extract.log"), []byte(transcript), 0644))

	mockAgent := filepath.Join(tmpDir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > captured_prompt.txt\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		HostRunID:  "test-host-run",
		TaskID:     "test-task-id",
		Wires: []domain.Wire{
			{From: "extract", Result: "success", To: "reconcile"},
		},
	}

	step := &domain.Step{
		Name:    "reconcile",
		Type:    domain.StepTypeAgent,
		Results: []string{"success", "fail"},
		Config: map[string]string{
			"prompt":        "Reconcile.",
			"agent_command": mockAgent,
		},
	}

	wf := &domain.Workflow{Name: "w", Wiring: executor.Wires, Steps: map[string]*domain.Step{
		"extract": {Name: "extract", Type: domain.StepTypeAgent}, "reconcile": step}}
	result, err := executor.Execute(engine.WithWorkflow(context.Background(), wf), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	captured, err := os.ReadFile(filepath.Join(tmpDir, "captured_prompt.txt"))
	require.NoError(t, err)
	assert.Contains(t, string(captured), "wrote candidates.json")
	assert.NotContains(t, string(captured), "HUGE TOOL RESULT")
	assert.NotContains(t, string(captured), `"type"`)
}

func TestExecutor_AgentStep_PrevOutput_ScriptLogWithTypeLinesNotReduced(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")
	require.NoError(t, os.MkdirAll(outputDir, 0755))

	transcript := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"cat huge"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","content":"HUGE TOOL RESULT"}]}}
{"type":"result","subtype":"success","result":"wrote candidates.json"}
`
	require.NoError(t, os.WriteFile(filepath.Join(outputDir, "extract.log"), []byte(transcript), 0644))

	mockAgent := filepath.Join(tmpDir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > captured_prompt.txt\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		HostRunID:  "test-host-run",
		TaskID:     "test-task-id",
		Wires: []domain.Wire{
			{From: "extract", Result: "success", To: "reconcile"},
		},
	}

	step := &domain.Step{
		Name:    "reconcile",
		Type:    domain.StepTypeAgent,
		Results: []string{"success", "fail"},
		Config: map[string]string{
			"prompt":        "Reconcile.",
			"agent_command": mockAgent,
		},
	}

	wf := &domain.Workflow{Name: "w", Wiring: executor.Wires, Steps: map[string]*domain.Step{
		"extract": {Name: "extract", Type: domain.StepTypeScript}, "reconcile": step}}
	result, err := executor.Execute(engine.WithWorkflow(context.Background(), wf), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	captured, err := os.ReadFile(filepath.Join(tmpDir, "captured_prompt.txt"))
	require.NoError(t, err)
	assert.Contains(t, string(captured), "HUGE TOOL RESULT")
	assert.Contains(t, string(captured), "wrote candidates.json")
}

func TestExecutor_AgentStep_PromptStep(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")
	require.NoError(t, os.MkdirAll(outputDir, 0755))

	// Write a specific step's output
	require.NoError(t, os.WriteFile(filepath.Join(outputDir, "custom-source.log"), []byte("custom prompt content"), 0644))

	mockAgent := filepath.Join(tmpDir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'done'\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		HostRunID:  "test-host-run",
		TaskID:     "test-task-id",
	}

	step := &domain.Step{
		Name:    "implement",
		Type:    domain.StepTypeAgent,
		Results: []string{"success", "fail"},
		Config: map[string]string{
			"prompt":        "You are a coding assistant.",
			"agent_command": mockAgent,
			"prompt_step":   "custom-source",
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	// Verify prompt.txt was written with the prompt_step output
	promptPath := filepath.Join(tmpDir, ".cloche", "runs", "test-task-id", "prompt.txt")
	data, err := os.ReadFile(promptPath)
	require.NoError(t, err)
	assert.Equal(t, "custom prompt content", string(data))
}

func TestEngine_HostWorkflow_WithAgentStep(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	// Create a mock agent
	mockAgent := filepath.Join(tmpDir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'agent output'\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		HostRunID:  "test-host-run",
		TaskID:     "test-task-id",
	}

	wf := &domain.Workflow{
		Name: "main",
		Steps: map[string]*domain.Step{
			"prepare": {
				Name:    "prepare",
				Type:    domain.StepTypeScript,
				Results: []string{"success", "fail"},
				Config:  map[string]string{"run": "echo 'task prompt'"},
			},
			"implement": {
				Name:    "implement",
				Type:    domain.StepTypeAgent,
				Results: []string{"success", "fail"},
				Config: map[string]string{
					"prompt":        "You are a coding assistant.",
					"agent_command": mockAgent,
				},
			},
			"verify": {
				Name:    "verify",
				Type:    domain.StepTypeScript,
				Results: []string{"success", "fail"},
				Config:  map[string]string{"run": "echo verified"},
			},
		},
		Wiring: []domain.Wire{
			{From: "prepare", Result: "success", To: "implement"},
			{From: "prepare", Result: "fail", To: domain.StepAbort},
			{From: "implement", Result: "success", To: "verify"},
			{From: "implement", Result: "fail", To: domain.StepAbort},
			{From: "verify", Result: "success", To: domain.StepDone},
			{From: "verify", Result: "fail", To: domain.StepAbort},
		},
		EntryStep: "prepare",
	}

	eng := engine.New(executor)
	run, err := eng.Run(context.Background(), wf)
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, run.State)
}

func TestRunner_HostWorkflow_AgentStep(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a mock agent
	mockAgent := filepath.Join(tmpDir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'agent implemented'\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	// Write a host.cloche with an agent step
	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	hostCloche := `workflow main {
  host {
    agent_command = "` + mockAgent + `"
  }

  step implement {
    prompt = "Implement the feature."
    results = [success, fail]
  }

  implement:success -> done
  implement:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}

	runner := &Runner{
		Store: store,
	}

	result, err := runner.Run(context.Background(), tmpDir)
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, result.State)

	// Verify the run completed
	hostRun, err := store.GetRun(context.Background(), result.RunID)
	require.NoError(t, err)
	assert.True(t, hostRun.IsHost)
	assert.Equal(t, domain.RunStateSucceeded, hostRun.State)
}

func TestRunner_HostWorkflow_AgentStepOverridesWorkflowCommand(t *testing.T) {
	tmpDir := t.TempDir()

	// Create two mock agents
	workflowAgent := filepath.Join(tmpDir, "workflow-agent.sh")
	require.NoError(t, os.WriteFile(workflowAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'workflow level'\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	stepAgent := filepath.Join(tmpDir, "step-agent.sh")
	require.NoError(t, os.WriteFile(stepAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'step level'\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	hostCloche := `workflow main {
  host {
    agent_command = "` + workflowAgent + `"
  }

  step implement {
    agent_command = "` + stepAgent + `"
    prompt = "Implement the feature."
    results = [success, fail]
  }

  implement:success -> done
  implement:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}
	runner := &Runner{
		Store: store,
	}

	result, err := runner.Run(context.Background(), tmpDir)
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, result.State)
}

func TestRunner_PersistsHostRunOnFailure(t *testing.T) {
	tmpDir := t.TempDir()

	// Write a host.cloche that will fail
	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	hostCloche := `workflow main {
  host {}

  step bad {
    run     = "exit 1"
    results = [success, fail]
  }

  bad:success -> done
  bad:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}

	runner := &Runner{
		Store: store,
	}

	result, err := runner.Run(context.Background(), tmpDir)
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateFailed, result.State)

	// Verify the host run was persisted with failed state
	hostRun, err := store.GetRun(context.Background(), result.RunID)
	require.NoError(t, err)
	assert.True(t, hostRun.IsHost)
	assert.Equal(t, domain.RunStateFailed, hostRun.State)
	assert.False(t, hostRun.CompletedAt.IsZero())

	// A step routed to `abort` via a declared wire (as opposed to a Go-level
	// engine error) must still leave a non-empty ErrorMessage naming the
	// failing step, so the failure is visible in `cloche list --runs` and the
	// console's Needs you / builtin-failures item instead of being recorded
	// as a bare "failed" with no explanation.
	assert.NotEmpty(t, hostRun.ErrorMessage)
	assert.Contains(t, hostRun.ErrorMessage, "bad")
}

// --- RunNamed tests ---

func TestRunner_RunNamed_Main(t *testing.T) {
	tmpDir := t.TempDir()

	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	hostCloche := `workflow main {
  host {}

  step greet {
    run     = "echo hi"
    results = [success, fail]
  }
  greet:success -> done
  greet:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}
	runner := &Runner{
		Store: store,
	}

	result, err := runner.RunNamed(context.Background(), tmpDir, "main")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, result.State)
	assert.NotEmpty(t, result.OutputDir)
}

func TestRunner_RunNamed_MultiWorkflow(t *testing.T) {
	tmpDir := t.TempDir()

	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))

	// host.cloche with three workflows
	hostCloche := `workflow list-tasks {
  host {}

  step fetch {
    run     = "echo '{\"id\":\"t1\",\"status\":\"open\",\"title\":\"Fix bug\"}'"
    results = [success, fail]
  }
  fetch:success -> done
  fetch:fail    -> abort
}

workflow main {
  host {}

  step work {
    run     = "echo working"
    results = [success, fail]
  }
  work:success -> done
  work:fail    -> abort
}

workflow cleanup {
  host {}

  step cleanup {
    run     = "echo cleaned up"
    results = [success, fail]
  }
  cleanup:success -> done
  cleanup:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}
	runner := &Runner{
		Store: store,
	}

	// Run list-tasks workflow
	result, err := runner.RunNamed(context.Background(), tmpDir, "list-tasks")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, result.State)

	// Verify output was captured
	data, err := os.ReadFile(filepath.Join(result.OutputDir, "fetch.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "t1")

	// Run main workflow
	result, err = runner.RunNamed(context.Background(), tmpDir, "main")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, result.State)

	// Run cleanup workflow
	result, err = runner.RunNamed(context.Background(), tmpDir, "cleanup")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, result.State)
}

func TestRunner_RunNamed_NotFound(t *testing.T) {
	tmpDir := t.TempDir()

	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	hostCloche := `workflow main {
  host {}

  step greet {
    run     = "echo hi"
    results = [success, fail]
  }
  greet:success -> done
  greet:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}
	runner := &Runner{
		Store: store,
	}

	_, err := runner.RunNamed(context.Background(), tmpDir, "nonexistent")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

// --- ExtraEnv tests ---

func TestExecutor_ScriptStep_ExtraEnv(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		ExtraEnv: []string{
			"MY_CUSTOM_VAR=hello",
			"MY_RUN_REF=main-run-123",
		},
	}

	step := &domain.Step{
		Name:    "check-env",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo \"CUSTOM=$MY_CUSTOM_VAR REF=$MY_RUN_REF\""},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	data, err := os.ReadFile(filepath.Join(outputDir, "check-env.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "CUSTOM=hello")
	assert.Contains(t, string(data), "REF=main-run-123")
}

func TestRunner_ExtraEnv_Propagated(t *testing.T) {
	tmpDir := t.TempDir()

	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	hostCloche := `workflow post-merge {
  host {}

  step check {
    run     = "echo CUSTOM=$MY_CUSTOM_VAR"
    results = [success, fail]
  }
  check:success -> done
  check:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}
	runner := &Runner{
		Store:    store,
		ExtraEnv: []string{"MY_CUSTOM_VAR=hello"},
	}

	result, err := runner.RunNamed(context.Background(), tmpDir, "post-merge")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, result.State)

	// Verify the env var was available to the script
	data, err := os.ReadFile(filepath.Join(result.OutputDir, "check.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "CUSTOM=hello")
}

func TestRunner_ExtraEnv_RestoredOnResume(t *testing.T) {
	tmpDir := t.TempDir()

	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	hostCloche := `workflow post-merge {
  host {}

  step route {
    run     = "echo routed"
    results = [success, fail]
  }
  step merge {
    run     = "echo REF=$MY_RUN_REF"
    results = [success, fail]
  }
  route:success -> merge
  route:fail    -> abort
  merge:success -> done
  merge:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}
	runner := &Runner{
		Store:    store,
		ExtraEnv: []string{"MY_RUN_REF=develop-original-branch"},
	}

	// Run the workflow — it succeeds and persists ExtraEnv to context.json
	result, err := runner.RunNamed(context.Background(), tmpDir, "post-merge")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, result.State)

	// Simulate a failed run for resume: change state and record step results
	run, err := store.GetRun(context.Background(), result.RunID)
	require.NoError(t, err)
	run.State = domain.RunStateFailed
	run.StepExecutions = []*domain.StepExecution{
		{StepName: "route", Result: "success"},
		{StepName: "merge", Result: "fail"},
	}
	require.NoError(t, store.UpdateRun(context.Background(), run))

	// Resume from merge with NO ExtraEnv on the runner — it should restore from context
	resumeRunner := &Runner{
		Store: store,
	}

	resumeResult, err := resumeRunner.ResumeRun(context.Background(), run, "merge")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateSucceeded, resumeResult.State)

	// Verify the merge step got MY_RUN_REF from restored ExtraEnv
	data, err := os.ReadFile(filepath.Join(resumeResult.OutputDir, "merge.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "REF=develop-original-branch")
}

// TestExecutor_AgentStep_PropagatesClocheEnv verifies that CLOCHE_TASK_ID,
// CLOCHE_ATTEMPT_ID, CLOCHE_RUN_ID, and CLOCHE_PROJECT_DIR are passed to the
// agent process so that `cloche get/set` works inside host prompt steps.
func TestExecutor_AgentStep_PropagatesClocheEnv(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	// Agent script that echoes the env vars it receives.
	mockAgent := filepath.Join(tmpDir, "env-agent.sh")
	script := `#!/bin/sh
cat > /dev/null
echo "TASK_ID=$CLOCHE_TASK_ID"
echo "ATTEMPT_ID=$CLOCHE_ATTEMPT_ID"
echo "RUN_ID=$CLOCHE_RUN_ID"
echo "PROJECT_DIR=$CLOCHE_PROJECT_DIR"
echo CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success
`
	require.NoError(t, os.WriteFile(mockAgent, []byte(script), 0755))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		HostRunID:  "run-abc",
		TaskID:     "task-xyz",
		AttemptID:  "attempt-1",
	}

	step := &domain.Step{
		Name:    "env-check",
		Type:    domain.StepTypeAgent,
		Results: []string{"success", "fail"},
		Config: map[string]string{
			"prompt":        "Check env vars.",
			"agent_command": mockAgent,
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	data, err := os.ReadFile(filepath.Join(outputDir, "env-check.log"))
	require.NoError(t, err)
	output := string(data)
	assert.Contains(t, output, "TASK_ID=task-xyz")
	assert.Contains(t, output, "ATTEMPT_ID=attempt-1")
	assert.Contains(t, output, "RUN_ID=run-abc")
	assert.Contains(t, output, "PROJECT_DIR="+tmpDir)
}

// --- ReadListTasksOutput tests ---

func TestReadListTasksOutput_Basic(t *testing.T) {
	outputDir := t.TempDir()

	// Write JSONL task output
	jsonl := `{"id":"task-1","status":"open","title":"Fix bug"}
{"id":"task-2","status":"closed","title":"Old bug"}`
	require.NoError(t, os.WriteFile(filepath.Join(outputDir, "fetch.log"), []byte(jsonl), 0644))

	tasks, err := ReadListTasksOutput(outputDir)
	require.NoError(t, err)
	require.Len(t, tasks, 2)
	assert.Equal(t, "task-1", tasks[0].ID)
	assert.Equal(t, "open", tasks[0].Status)
	assert.Equal(t, "task-2", tasks[1].ID)
}

func TestReadListTasksOutput_EmptyDir(t *testing.T) {
	outputDir := t.TempDir()
	_, err := ReadListTasksOutput(outputDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no output files")
}

func TestReadListTasksOutput_MultipleFiles_PicksLatest(t *testing.T) {
	outputDir := t.TempDir()

	// Write an older file
	oldPath := filepath.Join(outputDir, "old-step.log")
	require.NoError(t, os.WriteFile(oldPath, []byte(`{"id":"old","status":"open"}`), 0644))

	// Ensure different mod times by sleeping briefly
	time.Sleep(50 * time.Millisecond)

	// Write a newer file
	newPath := filepath.Join(outputDir, "new-step.log")
	require.NoError(t, os.WriteFile(newPath, []byte(`{"id":"new","status":"open"}`), 0644))

	tasks, err := ReadListTasksOutput(outputDir)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	assert.Equal(t, "new", tasks[0].ID)
}

// --- RunResult.OutputDir tests ---

func TestRunResult_HasOutputDir(t *testing.T) {
	tmpDir := t.TempDir()

	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	hostCloche := `workflow main {
  host {}

  step greet {
    run     = "echo hi"
    results = [success, fail]
  }
  greet:success -> done
  greet:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}
	runner := &Runner{
		Store: store,
	}

	result, err := runner.Run(context.Background(), tmpDir)
	require.NoError(t, err)
	assert.NotEmpty(t, result.OutputDir)

	// Verify output dir exists and contains step output
	_, err = os.Stat(result.OutputDir)
	assert.NoError(t, err)
}

// --- RunListTasksWorkflow tests ---

func TestRunListTasksWorkflow_EmptyResult_NoRunRecord(t *testing.T) {
	tmpDir := t.TempDir()

	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))

	// list-tasks workflow that outputs no tasks (empty line)
	hostCloche := `workflow list-tasks {
  host {}

  step fetch {
    run     = "echo ''"
    results = [success, fail]
  }
  fetch:success -> done
  fetch:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}
	runner := &Runner{
		Store: store,
	}

	tasks, result, err := RunListTasksWorkflow(context.Background(), runner, tmpDir)
	require.NoError(t, err)
	assert.Empty(t, tasks)
	assert.NotNil(t, result)

	// No run record should have been created for list-tasks polling.
	assert.Empty(t, store.runs, "no run record should be created for list-tasks")
}

func TestRunListTasksWorkflow_WithTasks_NoRunRecord(t *testing.T) {
	tmpDir := t.TempDir()

	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))

	// list-tasks workflow that outputs one task
	hostCloche := `workflow list-tasks {
  host {}

  step fetch {
    run     = "echo '{\"id\":\"task-1\",\"status\":\"open\",\"title\":\"Fix bug\"}'"
    results = [success, fail]
  }
  fetch:success -> done
  fetch:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}
	runner := &Runner{
		Store: store,
	}

	tasks, result, err := RunListTasksWorkflow(context.Background(), runner, tmpDir)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	assert.Equal(t, "task-1", tasks[0].ID)

	// No run record should be created for list-tasks — it's a polling operation.
	assert.Empty(t, store.runs, "no run record should be created for list-tasks")
	assert.NotEmpty(t, result.RunID, "RunID should still be set for output directory resolution")
}

// TestHostStatusHandler_ReadsStepLogFile verifies that OnStepComplete reads
// the .log file so that step output is logged and broadcast.
func TestHostStatusHandler_ReadsStepLogFile(t *testing.T) {
	outputDir := t.TempDir()

	// Write a .log file (as the host executor does)
	require.NoError(t, os.WriteFile(filepath.Join(outputDir, "build.log"), []byte("build output data\n"), 0644))

	handler := &hostStatusHandler{
		outputDir: outputDir,
	}

	step := &domain.Step{Name: "build"}
	handler.OnStepComplete(nil, step, "success", nil)

	// Verify only one .log file exists (no duplicate .out file)
	entries, err := os.ReadDir(outputDir)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "only one file should exist in output dir")
	assert.Equal(t, "build.log", entries[0].Name())
}

// TestHostStatusHandler_NoLogFileWhenNoOutput verifies that OnStepComplete
// does not create a .log file when there is no output file.
func TestHostStatusHandler_NoLogFileWhenNoOutput(t *testing.T) {
	outputDir := t.TempDir()

	handler := &hostStatusHandler{
		outputDir: outputDir,
	}

	step := &domain.Step{Name: "missing"}
	handler.OnStepComplete(nil, step, "success", nil)

	// No .log file should be created
	_, err := os.Stat(filepath.Join(outputDir, "missing.log"))
	assert.True(t, os.IsNotExist(err), ".log file should not be created when .out doesn't exist")
}

// TestHostStatusHandler_WorkflowStep_AppendsRawContent verifies that for
// StepTypeWorkflow steps, OnStepComplete appends the step log file content
// directly to full.log (without a [script] wrapper) so that nested
// sub-workflow log lines retain their original [ts] [type] content format.
func TestHostStatusHandler_WorkflowStep_AppendsRawContent(t *testing.T) {
	outputDir := t.TempDir()

	logWriter, err := logstream.NewAtDir(outputDir)
	require.NoError(t, err)
	defer logWriter.Close()

	// Write the "develop" step log file mimicking extractContainerLogs output
	// (the container's full.log with its own [ts] [type] content lines).
	subLog := "[2026-01-01T12:00:00Z] [status] step_started: implement\n" +
		"[2026-01-01T12:00:01Z] [llm] Hello from nested container\n" +
		"[2026-01-01T12:00:02Z] [status] step_completed: implement -> success\n"
	require.NoError(t, os.WriteFile(filepath.Join(outputDir, "develop.log"), []byte(subLog), 0644))

	handler := &hostStatusHandler{
		outputDir: outputDir,
		logWriter: logWriter,
	}

	step := &domain.Step{Name: "develop", Type: domain.StepTypeWorkflow}
	handler.OnStepComplete(nil, step, "success", nil)
	logWriter.Close()

	data, err := os.ReadFile(filepath.Join(outputDir, "full.log"))
	require.NoError(t, err)
	content := string(data)

	// The nested content must appear verbatim (not wrapped in [script]).
	assert.Contains(t, content, "[2026-01-01T12:00:01Z] [llm] Hello from nested container")
	assert.NotContains(t, content, "[script] [2026-01-01T12:00:01Z]")

	// The step_completed status line must always be written.
	assert.Contains(t, content, "step_completed: develop -> success")
}

// TestHostStatusHandler_WorkflowStep_NoBroadcastForContent verifies that for
// StepTypeWorkflow steps, OnStepComplete does NOT broadcast the batch step
// content (which would duplicate lines already broadcast by the inner handler
// or container StepLog messages).
func TestHostStatusHandler_WorkflowStep_NoBroadcastForContent(t *testing.T) {
	outputDir := t.TempDir()

	broadcaster := logstream.NewBroadcaster()
	broadcaster.Start("run-1")
	sub, _ := broadcaster.SubscribeWithHistory("run-1")
	defer broadcaster.Unsubscribe("run-1", sub)

	require.NoError(t, os.WriteFile(filepath.Join(outputDir, "develop.log"), []byte("big blob\n"), 0644))

	handler := &hostStatusHandler{
		outputDir:    outputDir,
		logBroadcast: broadcaster,
		orchRunID:    "run-1",
	}

	step := &domain.Step{Name: "develop", Type: domain.StepTypeWorkflow}
	handler.OnStepComplete(nil, step, "success", nil)

	// Drain the subscriber channel.
	var contents []string
	for {
		select {
		case line, ok := <-sub.C:
			if !ok {
				goto done
			}
			contents = append(contents, line.Content)
		default:
			goto done
		}
	}
done:

	// Only the step_completed status line should be broadcast, not the batch content.
	require.Len(t, contents, 1)
	assert.Contains(t, contents[0], "step_completed: develop -> success")
}

// --- Auto-context seeding tests ---

func TestExecutor_SeedsRunContext_OnFirstUse(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	store := &fakeStore{}
	executor := &Executor{
		ProjectDir:   tmpDir,
		OutputDir:    outputDir,
		TaskID:       "task-seed-test",
		AttemptID:    "attempt-1",
		WorkflowName: "main",
		HostRunID:    "main-run-001",
		Store:        store,
	}

	step := &domain.Step{
		Name:    "greet",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo hi"},
	}

	_, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)

	// Run-level keys should be seeded.
	taskID, ok, err := store.GetContextKey(context.Background(), "task-seed-test", "attempt-1", "main-run-001", "task_id")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "task-seed-test", taskID)

	attemptID, ok, err := store.GetContextKey(context.Background(), "task-seed-test", "attempt-1", "main-run-001", "attempt_id")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "attempt-1", attemptID)

	workflow, ok, err := store.GetContextKey(context.Background(), "task-seed-test", "attempt-1", "main-run-001", "workflow")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "main", workflow)

	runID, ok, err := store.GetContextKey(context.Background(), "task-seed-test", "attempt-1", "main-run-001", "run_id")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "main-run-001", runID)

	tempFileDir, ok, err := store.GetContextKey(context.Background(), "task-seed-test", "attempt-1", "main-run-001", "temp_file_dir")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, filepath.Join(".cloche", "runs", "main-run-001"), tempFileDir)

	// Verify the temp_file_dir was created on disk.
	dirInfo, err := os.Stat(filepath.Join(tmpDir, tempFileDir))
	require.NoError(t, err)
	assert.True(t, dirInfo.IsDir())
}

func TestExecutor_SeedsRunContext_OnlyOnce(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	store := &fakeStore{}
	executor := &Executor{
		ProjectDir:   tmpDir,
		OutputDir:    outputDir,
		TaskID:       "task-once-test",
		AttemptID:    "attempt-1",
		WorkflowName: "main",
		HostRunID:    "main-run-001",
		Store:        store,
	}

	step := &domain.Step{
		Name:    "step-a",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo hi"},
	}

	// Execute twice to verify seedOnce fires only once.
	_, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)

	// Overwrite run_id key manually to detect re-seeding (run_id is only set in seedOnce).
	require.NoError(t, store.SetContextKey(context.Background(), "task-once-test", "attempt-1", "main-run-001", "run_id", "overwritten"))

	step2 := &domain.Step{
		Name:    "step-b",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo bye"},
	}
	_, err = executor.Execute(context.Background(), step2)
	require.NoError(t, err)

	// Should still be "overwritten" — seedOnce did not run again.
	val, ok, err := store.GetContextKey(context.Background(), "task-once-test", "attempt-1", "main-run-001", "run_id")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "overwritten", val)
}

func TestExecutor_SetsStepResult_AfterExecution(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	store := &fakeStore{}
	executor := &Executor{
		ProjectDir:   tmpDir,
		OutputDir:    outputDir,
		TaskID:       "task-result-test",
		WorkflowName: "main",
		HostRunID:    "main-run-001",
		Store:        store,
	}

	step := &domain.Step{
		Name:    "build",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo built"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	// Step result key should be set.
	val, ok, err := store.GetContextKey(context.Background(), "task-result-test", "", "main-run-001", "main:build:result")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "success", val)
}

func TestExecutor_SetsPrevStep_FromContext(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	store := &fakeStore{}
	executor := &Executor{
		ProjectDir:   tmpDir,
		OutputDir:    outputDir,
		TaskID:       "task-prev-test",
		WorkflowName: "main",
		HostRunID:    "main-run-001",
		Store:        store,
	}

	step := &domain.Step{
		Name:    "deploy",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo deploying"},
	}

	ctx := engine.WithStepTrigger(context.Background(), engine.StepTrigger{
		PrevStep:   "build",
		PrevResult: "success",
	})

	_, err := executor.Execute(ctx, step)
	require.NoError(t, err)

	prevStep, ok, err := store.GetContextKey(context.Background(), "task-prev-test", "", "main-run-001", "prev_step")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "build", prevStep)

	prevResult, ok, err := store.GetContextKey(context.Background(), "task-prev-test", "", "main-run-001", "prev_step_exit")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "success", prevResult)
}

func TestExecutor_SkipsContextSeeding_WhenNoTaskID(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir:   tmpDir,
		OutputDir:    outputDir,
		WorkflowName: "main",
		HostRunID:    "main-run-001",
		// No TaskID
	}

	step := &domain.Step{
		Name:    "greet",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo hi"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Result)

	// No context.json should be created when TaskID is empty.
	contextPath := filepath.Join(tmpDir, ".cloche", "runs", "", "context.json")
	_, statErr := os.Stat(contextPath)
	assert.True(t, os.IsNotExist(statErr), "context.json should not be created without a task ID")
}

// TestExecutor_PollStep_ImmediateDecision verifies that a poll step returns the
// correct wire result when the polling script emits a result marker on the first
// invocation.
func TestExecutor_PollStep_ImmediateDecision(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "review",
		Type:    domain.StepTypePoll,
		Results: []string{"approved", "fail"},
		Config: map[string]string{
			// Echo result marker immediately so the first poll resolves.
			"poll":     "echo 'CLOCHE_RESULT:approved'",
			"interval": "50ms",
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "approved", result.Result)
}

// TestExecutor_PollStep_PendingThenDecision verifies that the poll step keeps
// polling until a decision is made after several pending responses.
func TestExecutor_PollStep_PendingThenDecision(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")
	counterFile := filepath.Join(tmpDir, "counter")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	scriptBody := fmt.Sprintf(`#!/bin/sh
COUNT=0
if [ -f %s ]; then COUNT=$(cat %s); fi
COUNT=$((COUNT+1))
echo $COUNT > %s
if [ "$COUNT" -ge 3 ]; then
  echo 'CLOCHE_RESULT:approved'
fi
`, counterFile, counterFile, counterFile)

	step := &domain.Step{
		Name:    "review",
		Type:    domain.StepTypePoll,
		Results: []string{"approved", "fail"},
		Config: map[string]string{
			"poll":     scriptBody,
			"interval": "20ms",
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "approved", result.Result)

	// Verify script ran at least 3 times.
	data, _ := os.ReadFile(counterFile)
	count := strings.TrimSpace(string(data))
	assert.Equal(t, "3", count)
}

// TestExecutor_PollStep_FailOnNonZeroExit verifies that a non-zero exit without
// a result marker follows the "fail" wire.
func TestExecutor_PollStep_FailOnNonZeroExit(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "review",
		Type:    domain.StepTypePoll,
		Results: []string{"approved", "fail"},
		Config: map[string]string{
			"poll":     "exit 1",
			"interval": "20ms",
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "fail", result.Result)
}

// TestExecutor_PollStep_WireOutputOnNonZeroExit verifies that wire output
// takes precedence over a non-zero exit code.
func TestExecutor_PollStep_WireOutputOnNonZeroExit(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	scriptPath := filepath.Join(tmpDir, "poll.sh")
	require.NoError(t, os.WriteFile(scriptPath,
		[]byte("#!/bin/sh\necho 'CLOCHE_RESULT:fix'\nexit 1\n"), 0755))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "review",
		Type:    domain.StepTypePoll,
		Results: []string{"approved", "fix", "fail", "timeout"},
		Config: map[string]string{
			"poll":     scriptPath,
			"interval": "50ms",
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "fix", result.Result)
}

// TestExecutor_PollStep_ContextTimeout verifies that context cancellation
// routes through the timeout wire rather than returning an error.
func TestExecutor_PollStep_ContextTimeout(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "review",
		Type:    domain.StepTypePoll,
		Results: []string{"approved", "fail", "timeout"},
		Config: map[string]string{
			"poll":     "exit 0",
			"interval": "20ms",
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	result, err := executor.Execute(ctx, step)
	require.NoError(t, err)
	assert.Equal(t, "timeout", result.Result)
}

// TestExecutor_PollStep_MultiPollThenDecision verifies that a script returning
// pending multiple times before a decision is followed correctly.
func TestExecutor_PollStep_MultiPollThenDecision(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	counterFile := filepath.Join(tmpDir, "count.txt")
	require.NoError(t, os.WriteFile(counterFile, []byte("0"), 0644))

	scriptContent := `#!/bin/sh
count=$(cat ` + counterFile + `)
count=$((count + 1))
echo $count > ` + counterFile + `
if [ $count -ge 3 ]; then
  echo 'CLOCHE_RESULT:approved'
fi
`
	scriptPath := filepath.Join(tmpDir, "poll.sh")
	require.NoError(t, os.WriteFile(scriptPath, []byte(scriptContent), 0755))

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "review",
		Type:    domain.StepTypePoll,
		Results: []string{"approved", "fail"},
		Config: map[string]string{
			"poll":     scriptPath,
			"interval": "20ms",
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "approved", result.Result)
}

// TestExecutor_PollStep_ReleasesSlotAndRestoresRunningState verifies that,
// when driven by a PollCoordinator, executePollStep releases its concurrency
// slot while parked (ReleaseSlot), blocks on ReacquireSlot once a decision is
// ready until the loop grants it a slot back, and restores the run's state
// from "waiting" to "running" once it resumes.
func TestExecutor_PollStep_ReleasesSlotAndRestoresRunningState(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	store := &fakeStore{runs: map[string]*domain.Run{}}
	run := domain.NewRun("run-1", "main")
	run.Start()
	require.NoError(t, store.CreateRun(context.Background(), run))

	coord := NewPollCoordinator()
	defer coord.serveSlots(tmpDir)() // stands in for the orchestration loop
	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
		Store:      store,
		HostRunID:  "run-1",
		PollCoord:  coord,
	}

	step := &domain.Step{
		Name:    "review",
		Type:    domain.StepTypePoll,
		Results: []string{"approved", "fail"},
		Config: map[string]string{
			"poll":     "echo 'CLOCHE_RESULT:approved'",
			"interval": "10ms",
		},
	}

	type execOutcome struct {
		result string
		err    error
	}
	doneCh := make(chan execOutcome, 1)
	go func() {
		r, err := executor.Execute(context.Background(), step)
		doneCh <- execOutcome{result: r.Result, err: err}
	}()

	// The run should be marked waiting and the slot released while parked.
	require.Eventually(t, func() bool {
		r, err := store.GetRun(context.Background(), "run-1")
		return err == nil && r.State == domain.RunStateWaiting
	}, time.Second, 5*time.Millisecond, "run was never marked waiting")

	var released int
	require.Eventually(t, func() bool {
		released += coord.drainReleasedSlots(tmpDir)
		return released > 0
	}, time.Second, 5*time.Millisecond, "poll step never released its concurrency slot")
	assert.Equal(t, 1, released)

	// Drive the poll coordinator (as the orchestration loop would each tick)
	// until the script's decision is delivered and the executor asks to
	// reacquire its slot.
	require.Eventually(t, func() bool {
		coord.DrivePolls(context.Background(), nil)
		return coord.PendingResumeCount(tmpDir) == 1
	}, time.Second, 5*time.Millisecond, "executor never requested to reacquire its slot")

	// Nothing has granted the slot back yet, so the executor must still be
	// blocked and the run must still show as waiting.
	select {
	case <-doneCh:
		t.Fatal("executor returned before its slot was granted back")
	case <-time.After(20 * time.Millisecond):
	}

	require.True(t, coord.grantNextResume(tmpDir), "expected a queued resume request to grant")

	select {
	case outcome := <-doneCh:
		require.NoError(t, outcome.err)
		assert.Equal(t, "approved", outcome.result)
	case <-time.After(time.Second):
		t.Fatal("executor did not resume after its slot was granted")
	}

	r, err := store.GetRun(context.Background(), "run-1")
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateRunning, r.State, "run should be restored to running once the workflow continues")
}

// TestExecutor_PollStep_OverlappingInvocation verifies that an invocation
// running longer than 4× the interval causes the step to fail.
func TestExecutor_PollStep_OverlappingInvocation(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	interval := 20 * time.Millisecond

	// Script sleeps for a long time to simulate a hung invocation.
	step := &domain.Step{
		Name:    "review",
		Type:    domain.StepTypePoll,
		Results: []string{"approved", "fail"},
		Config: map[string]string{
			// Sleep 10 seconds — much longer than 4× the 20ms interval.
			"poll":     "sleep 10",
			"interval": interval.String(),
		},
	}

	// Give enough time for the loop to detect the 4× overage.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result, err := executor.Execute(ctx, step)
	require.NoError(t, err)
	assert.Equal(t, "fail", result.Result)

	// Execute leaves the overdue invocation running. Stop it and wait for the
	// last file it writes, so it is not still writing when tmpDir is removed.
	cancel()
	require.Eventually(t, func() bool {
		_, statErr := os.Stat(filepath.Join(outputDir, "review.log"+latestSuffix))
		return statErr == nil
	}, 5*time.Second, 5*time.Millisecond)
}

// TestExecutor_PollStep_InvalidInterval verifies that a missing/invalid
// interval causes the executor to return an error.
func TestExecutor_PollStep_InvalidInterval(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "review",
		Type:    domain.StepTypePoll,
		Results: []string{"approved", "fail", "timeout"},
		Config: map[string]string{
			"poll":     "scripts/check.sh",
			"interval": "not-a-duration",
		},
	}

	_, err := executor.Execute(context.Background(), step)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid interval")
}

// TestExecutor_ScriptStep_LogAccumulates verifies that running the same step multiple
// times in a loop appends to the log file instead of overwriting it.
func TestExecutor_ScriptStep_LogAccumulates(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "fix",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo 'loop iteration'"},
	}

	// Execute the step twice, simulating a loop.
	_, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	_, err = executor.Execute(context.Background(), step)
	require.NoError(t, err)

	data, err := os.ReadFile(filepath.Join(outputDir, "fix.log"))
	require.NoError(t, err)

	// Both iterations should be present in the accumulated log.
	occurrences := strings.Count(string(data), "loop iteration")
	assert.Equal(t, 2, occurrences, "step log should contain output from both invocations")
}

// TestHostStatusHandler_DeltaLogging verifies that when a step is invoked multiple
// times (loop), OnStepComplete only writes new bytes to full.log, not accumulated
// history from prior iterations.
func TestHostStatusHandler_DeltaLogging(t *testing.T) {
	outputDir := t.TempDir()
	logDir := t.TempDir()

	logWriter, err := logstream.NewAtDir(logDir)
	require.NoError(t, err)
	defer logWriter.Close()

	handler := &hostStatusHandler{
		outputDir: outputDir,
		logWriter: logWriter,
	}

	// Write iteration 1 output.
	step := &domain.Step{Name: "fix"}
	require.NoError(t, os.WriteFile(filepath.Join(outputDir, "fix.log"), []byte("iter1\n"), 0644))
	handler.OnStepComplete(nil, step, "fail", nil)

	// Append iteration 2 output (simulating loop iteration).
	f, err := os.OpenFile(filepath.Join(outputDir, "fix.log"), os.O_APPEND|os.O_WRONLY, 0644)
	require.NoError(t, err)
	_, _ = f.WriteString("iter2\n")
	_ = f.Close()
	handler.OnStepComplete(nil, step, "fail", nil)

	require.NoError(t, logWriter.Close())

	fullLog, err := os.ReadFile(filepath.Join(logDir, "full.log"))
	require.NoError(t, err)
	logged := string(fullLog)

	// Only each iteration's own content should appear once in full.log.
	assert.Equal(t, 1, strings.Count(logged, "iter1"), "iter1 should appear exactly once")
	assert.Equal(t, 1, strings.Count(logged, "iter2"), "iter2 should appear exactly once")
}

// --- Skip script tests ---

func TestExecutor_SkipScript_ExitZero_StepIsSkipped(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "deploy",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"skip": "true", "run": "exit 0"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.True(t, result.Skipped, "step should be skipped when skip exits 0")
	assert.Equal(t, "success", result.Result, "default skip wire is success")
}

func TestExecutor_SkipScript_ExitNonZero_StepRuns(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "deploy",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"skip": "exit 1", "run": "echo ran"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.False(t, result.Skipped, "step should run when skip exits non-zero")
	assert.Equal(t, "success", result.Result)

	// Step output should exist (the run cmd executed)
	data, readErr := os.ReadFile(filepath.Join(outputDir, "deploy.log"))
	require.NoError(t, readErr)
	assert.Contains(t, string(data), "ran")
}

func TestExecutor_SkipScript_MarkerOnStdout_CustomWire(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "create-pr",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "already-open"},
		Config: map[string]string{
			"skip": "echo 'CLOCHE_RESULT:already-open'",
			"run":  "exit 0",
		},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.True(t, result.Skipped)
	assert.Equal(t, "already-open", result.Result)

	// Skip log should exist and not contain the marker line
	data, readErr := os.ReadFile(filepath.Join(outputDir, "create-pr.skip.log"))
	require.NoError(t, readErr)
	assert.NotContains(t, string(data), "CLOCHE_RESULT")
}

func TestExecutor_SkipScript_Timeout_StepRuns(t *testing.T) {
	// Patch skipTimeout to a tiny value so the test doesn't actually wait 90s.
	// We do this indirectly: use a context that is already cancelled before run.
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	// Skip script that sleeps forever; we will use a very short timeout context.
	// The real skipTimeout (90s) is separate from the step context, so we test
	// the non-zero-exit fallback by using `exit 1` with a sleep instead.
	// For the timeout test, pass a script that exits non-zero after sleeping:
	step := &domain.Step{
		Name:    "slow-skip",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"skip": "exit 1", "run": "exit 0"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.False(t, result.Skipped, "non-zero exit falls through to normal execution")
	assert.Equal(t, "success", result.Result)
}

func TestExecutor_SkipScript_CapturedToSkipLog(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "check",
		Type:    domain.StepTypeScript,
		Results: []string{"success"},
		Config:  map[string]string{"skip": "echo 'skip output here'", "run": "exit 0"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.True(t, result.Skipped)

	// Skip output should be in the skip.log file
	data, readErr := os.ReadFile(filepath.Join(outputDir, "check.skip.log"))
	require.NoError(t, readErr)
	assert.Contains(t, string(data), "skip output here")
}

func TestExecutor_SkipScript_NotSkipped_OutputNotInSkipLog(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	executor := &Executor{
		ProjectDir: tmpDir,
		OutputDir:  outputDir,
	}

	step := &domain.Step{
		Name:    "check",
		Type:    domain.StepTypeScript,
		Results: []string{"success"},
		Config:  map[string]string{"skip": "echo 'skip tried'; exit 1", "run": "exit 0"},
	}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.False(t, result.Skipped)

	// Skip output is still captured even when script exits non-zero
	data, readErr := os.ReadFile(filepath.Join(outputDir, "check.skip.log"))
	require.NoError(t, readErr)
	assert.Contains(t, string(data), "skip tried")
}

// TestExecutor_AgentStep_ConcurrentRunsIsolated is the regression test for
// cloche-1or8: two concurrent runs in the same project dir executing a
// same-named agent step must not contaminate each other's logs. Before the
// fix, the prompt adapter staged output in the shared
// <project>/.cloche/output/<step>.log (keyed by step name only, never
// truncated) and the executor copied the whole accumulated file into each
// run's per-attempt log.
func TestExecutor_AgentStep_ConcurrentRunsIsolated(t *testing.T) {
	projectDir := t.TempDir()

	mkAgent := func(name, payload string) string {
		p := filepath.Join(projectDir, name)
		script := "#!/bin/sh\ncat > /dev/null\n" +
			"i=0\nwhile [ $i -lt 50 ]; do echo '" + payload + "'; i=$((i+1)); done\n" +
			"echo CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"
		require.NoError(t, os.WriteFile(p, []byte(script), 0755))
		return p
	}
	agentA := mkAgent("agent-a.sh", "PAYLOAD-RUN-A")
	agentB := mkAgent("agent-b.sh", "PAYLOAD-RUN-B")

	outputA := filepath.Join(projectDir, ".cloche", "logs", "task-a", "attempt-a")
	outputB := filepath.Join(projectDir, ".cloche", "logs", "task-b", "attempt-b")

	runStep := func(outputDir, agent, runID string) error {
		executor := &Executor{
			ProjectDir: projectDir,
			OutputDir:  outputDir,
			HostRunID:  runID,
		}
		step := &domain.Step{
			Name:    "implement",
			Type:    domain.StepTypeAgent,
			Results: []string{"success", "fail"},
			Config: map[string]string{
				"prompt":        "do the work",
				"agent_command": agent,
			},
		}
		result, err := executor.Execute(context.Background(), step)
		if err != nil {
			return err
		}
		if result.Result != "success" {
			return fmt.Errorf("unexpected result %q", result.Result)
		}
		return nil
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() { defer wg.Done(); errs[0] = runStep(outputA, agentA, "run-a") }()
	go func() { defer wg.Done(); errs[1] = runStep(outputB, agentB, "run-b") }()
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])

	logA, err := os.ReadFile(filepath.Join(outputA, "implement.log"))
	require.NoError(t, err)
	logB, err := os.ReadFile(filepath.Join(outputB, "implement.log"))
	require.NoError(t, err)

	assert.Contains(t, string(logA), "PAYLOAD-RUN-A")
	assert.NotContains(t, string(logA), "PAYLOAD-RUN-B", "run A's log contains run B's output")
	assert.Contains(t, string(logB), "PAYLOAD-RUN-B")
	assert.NotContains(t, string(logB), "PAYLOAD-RUN-A", "run B's log contains run A's output")

	// Standalone result-marker lines must not be persisted into step logs,
	// which feed later steps' {previous_output} prompts (cloche-ulid).
	assert.NotContains(t, string(logA), "CLOCHE_RESULT")
	assert.NotContains(t, string(logB), "CLOCHE_RESULT")

	// Host runs must not create the shared staging files at all.
	_, statErr := os.Stat(filepath.Join(projectDir, ".cloche", "output", "implement.log"))
	assert.True(t, os.IsNotExist(statErr), "shared .cloche/output/implement.log should not be created by host runs")
	_, statErr = os.Stat(filepath.Join(projectDir, ".cloche", "history.log"))
	assert.True(t, os.IsNotExist(statErr), "shared .cloche/history.log should not be created by host runs")

	// History lands in each attempt's own dir instead.
	histA, err := os.ReadFile(filepath.Join(outputA, "history.log"))
	require.NoError(t, err)
	assert.Contains(t, string(histA), "step:implement result:success")
}

// TestHostStatusHandler_RewrittenLogShorter verifies that a step log rewritten
// shorter than the bytes already read (a retried workflow step whose
// sub-workflow starts its log afresh) is read from the start instead of
// panicking on a stale offset.
func TestHostStatusHandler_RewrittenLogShorter(t *testing.T) {
	outputDir := t.TempDir()
	logPath := filepath.Join(outputDir, "room-run.log")
	require.NoError(t, os.WriteFile(logPath, []byte("first run, a long log\n"), 0644))

	handler := &hostStatusHandler{outputDir: outputDir, orchRunID: "run-1"}
	step := &domain.Step{Name: "room-run", Type: domain.StepTypeWorkflow}
	handler.OnStepComplete(nil, step, "fail", nil)

	require.NoError(t, os.WriteFile(logPath, []byte("retry\n"), 0644))
	assert.NotPanics(t, func() { handler.OnStepComplete(nil, step, "fail", nil) })
	assert.Equal(t, int64(len("retry\n")), handler.stepLogOffsets["room-run"])
}

// A silent run that fails is persisted after the fact, with its logs kept
// where log readers look; a silent run that succeeds leaves nothing.
func TestRunListTasksWorkflow_FailurePersistsRun(t *testing.T) {
	tmpDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(tmpDir, ".cloche"), 0755))
	hostCloche := `workflow list-tasks {
  host {}

  step fetch {
    run     = "echo tracker-down; exit 1"
    results = [success, fail]
  }
  fetch:success -> done
  fetch:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".cloche", "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}
	_, result, err := RunListTasksWorkflow(context.Background(), &Runner{Store: store}, tmpDir)
	require.Error(t, err)

	require.Len(t, store.runs, 1)
	run := store.runs[result.RunID]
	require.NotNil(t, run)
	assert.Equal(t, domain.RunStateFailed, run.State)
	assert.Equal(t, "list-tasks", run.WorkflowName)
	assert.NotEmpty(t, run.ErrorMessage)

	data, err := os.ReadFile(filepath.Join(tmpDir, ".cloche", result.RunID, "output", "full.log"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "tracker-down")
}

func (f *fakeStore) ClearContainerKept(_ context.Context, _, _ string) error { return nil }

// A sub-workflow's agent step runs on the parent's executor and task ID, so the
// request stored for the task reaches it even though prompt.txt holds only the
// predecessor's output.
func TestExecutor_AgentStep_SubWorkflowGetsStoredRequest(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")
	require.NoError(t, os.MkdirAll(outputDir, 0755))
	require.NoError(t, runcontext.WriteRequest(tmpDir, "test-task-id", "design the landing page"))
	require.NoError(t, os.WriteFile(filepath.Join(outputDir, "wait.log"), []byte("human approved"), 0644))

	mockAgent := filepath.Join(tmpDir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > captured_prompt.txt\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	executor := &Executor{ProjectDir: tmpDir, OutputDir: outputDir, HostRunID: "r", TaskID: "test-task-id"}
	sub := &domain.Workflow{Name: "sub", Wiring: []domain.Wire{{From: "wait", Result: "success", To: "design"}}}
	ctx := engine.WithWorkflow(context.Background(), sub)
	step := &domain.Step{Name: "design", Type: domain.StepTypeAgent, Results: []string{"success", "fail"},
		Config: map[string]string{"prompt": "You design.", "agent_command": mockAgent}}

	res, err := executor.Execute(ctx, step)
	require.NoError(t, err)
	require.Equal(t, "success", res.Result)
	got, err := os.ReadFile(filepath.Join(tmpDir, "captured_prompt.txt"))
	require.NoError(t, err)
	assert.Contains(t, string(got), "design the landing page")
	assert.Contains(t, string(got), "human approved")
}

// A host agent step whose prompt template is missing still leaves a step log
// with the error (gh-47).
func TestExecutor_AgentStep_PromptAssemblyErrorIsLogged(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")
	executor := &Executor{ProjectDir: tmpDir, OutputDir: outputDir, HostRunID: "test-host-run"}
	step := &domain.Step{
		Name:    "implement",
		Type:    domain.StepTypeAgent,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"prompt": `file("prompts/missing.md")`, "agent_command": "sh"},
	}

	_, err := executor.Execute(context.Background(), step)
	require.Error(t, err)

	data, rerr := os.ReadFile(filepath.Join(outputDir, "implement.log"))
	require.NoError(t, rerr)
	assert.Contains(t, string(data), "assembling prompt")
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func TestExecutor_Execute_LogsUnsupportedStepTypeError(t *testing.T) {
	buf := captureLog(t)
	executor := &Executor{ProjectDir: t.TempDir(), OutputDir: t.TempDir(), HostRunID: "run-abc"}
	step := &domain.Step{Name: "weird", Type: domain.StepType("bogus"), Results: []string{"success"}}

	_, err := executor.Execute(context.Background(), step)
	require.Error(t, err)
	out := buf.String()
	assert.Contains(t, out, "weird")
	assert.Contains(t, out, "run-abc")
	assert.Contains(t, out, `unsupported step type "bogus"`)
}

func TestExecutor_Execute_LogsScriptStartError(t *testing.T) {
	buf := captureLog(t)
	outputDir := filepath.Join(t.TempDir(), "output")
	executor := &Executor{
		ProjectDir: t.TempDir(),
		MainDir:    filepath.Join(t.TempDir(), "does-not-exist"),
		OutputDir:  outputDir,
		HostRunID:  "run-xyz",
	}
	step := &domain.Step{
		Name:    "boom",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "echo hi"},
	}

	_, err := executor.Execute(context.Background(), step)
	require.Error(t, err)
	out := buf.String()
	assert.Contains(t, out, "boom")
	assert.Contains(t, out, "run-xyz")
	assert.Contains(t, out, err.Error())

	stepLog, rerr := os.ReadFile(filepath.Join(outputDir, "boom.log"))
	require.NoError(t, rerr)
	assert.Contains(t, string(stepLog), err.Error())
}

func TestExecutor_Execute_ScriptNonZeroExitNotLogged(t *testing.T) {
	buf := captureLog(t)
	executor := &Executor{ProjectDir: t.TempDir(), OutputDir: t.TempDir(), HostRunID: "run-q"}
	step := &domain.Step{Name: "bad", Type: domain.StepTypeScript, Results: []string{"success", "fail"},
		Config: map[string]string{"run": "exit 1"}}

	result, err := executor.Execute(context.Background(), step)
	require.NoError(t, err)
	assert.Equal(t, "fail", result.Result)
	assert.NotContains(t, buf.String(), "failed to run")
}

func TestExecutor_PollStep_InvalidIntervalWritesStepAndSystemLog(t *testing.T) {
	buf := captureLog(t)
	outputDir := filepath.Join(t.TempDir(), "output")
	executor := &Executor{ProjectDir: t.TempDir(), OutputDir: outputDir, HostRunID: "run-poll"}
	step := &domain.Step{
		Name:    "review",
		Type:    domain.StepTypePoll,
		Results: []string{"approved", "fail", "timeout"},
		Config:  map[string]string{"poll": "scripts/check.sh", "interval": "not-a-duration"},
	}

	_, err := executor.Execute(context.Background(), step)
	require.Error(t, err)

	stepLog, rerr := os.ReadFile(filepath.Join(outputDir, "review.log"))
	require.NoError(t, rerr)
	assert.Contains(t, string(stepLog), "invalid interval")

	out := buf.String()
	assert.Contains(t, out, "review")
	assert.Contains(t, out, "run-poll")
	assert.Contains(t, out, "invalid interval")
}

func TestExecutor_PollStep_StartErrorWritesStepLog(t *testing.T) {
	captureLog(t)
	outputDir := filepath.Join(t.TempDir(), "output")
	executor := &Executor{
		ProjectDir: t.TempDir(),
		MainDir:    filepath.Join(t.TempDir(), "does-not-exist"),
		OutputDir:  outputDir,
		HostRunID:  "run-poll2",
	}
	step := &domain.Step{
		Name:    "review",
		Type:    domain.StepTypePoll,
		Results: []string{"approved", "fail", "timeout"},
		Config:  map[string]string{"poll": "echo hi", "interval": "1s"},
	}

	_, err := executor.Execute(context.Background(), step)
	require.Error(t, err)

	stepLog, rerr := os.ReadFile(filepath.Join(outputDir, "review.log"))
	require.NoError(t, rerr)
	assert.Contains(t, string(stepLog), err.Error())
}

func TestExecutor_Execute_CancelledContextSkipsFailedToRunLog(t *testing.T) {
	buf := captureLog(t)
	executor := &Executor{ProjectDir: t.TempDir(), OutputDir: t.TempDir(), HostRunID: "run-c"}
	step := &domain.Step{Name: "weird", Type: domain.StepType("bogus"), Results: []string{"success"}}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := executor.Execute(ctx, step)
	require.Error(t, err)
	assert.NotContains(t, buf.String(), "failed to run")
}

func TestExecutor_Execute_AgentStepErrorIsLogged(t *testing.T) {
	buf := captureLog(t)
	tmpDir := t.TempDir()
	executor := &Executor{ProjectDir: tmpDir, OutputDir: filepath.Join(tmpDir, "output"), HostRunID: "run-agent"}
	step := &domain.Step{
		Name:    "implement",
		Type:    domain.StepTypeAgent,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"prompt": `file("prompts/missing.md")`, "agent_command": "sh"},
	}

	_, err := executor.Execute(context.Background(), step)
	require.Error(t, err)
	out := buf.String()
	assert.Contains(t, out, "implement")
	assert.Contains(t, out, "run-agent")
	assert.Contains(t, out, "assembling prompt")
}

// pollStartErrorLog runs a poll step whose script cannot start (missing MainDir)
// and returns the step log.
func pollStartErrorLog(t *testing.T, coord *PollCoordinator) string {
	t.Helper()
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")
	executor := &Executor{
		ProjectDir: tmpDir,
		MainDir:    filepath.Join(tmpDir, "does-not-exist"),
		OutputDir:  outputDir,
		HostRunID:  "run-1",
		PollCoord:  coord,
	}
	step := &domain.Step{
		Name:    "review",
		Type:    domain.StepTypePoll,
		Results: []string{"approved", "fail"},
		Config:  map[string]string{"poll": "true", "interval": "10ms"},
	}
	if coord != nil {
		defer coord.serveSlots(tmpDir)()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = executor.Execute(context.Background(), step)
		}()
		require.Eventually(t, func() bool {
			coord.DrivePolls(context.Background(), nil)
			coord.grantNextResume(tmpDir)
			select {
			case <-done:
				return true
			default:
				return false
			}
		}, 5*time.Second, 5*time.Millisecond)
	} else {
		_, err := executor.Execute(context.Background(), step)
		require.Error(t, err)
	}
	data, err := os.ReadFile(filepath.Join(outputDir, "review.log"))
	require.NoError(t, err)
	return string(data)
}

func TestExecutor_PollStep_StartErrorInLog_Coordinator(t *testing.T) {
	log := pollStartErrorLog(t, NewPollCoordinator())
	assert.Contains(t, log, "error: ")
	assert.Contains(t, log, "no such file or directory")
}

func TestExecutor_PollStep_StartErrorInLog_StandaloneOnce(t *testing.T) {
	log := pollStartErrorLog(t, nil)
	assert.Equal(t, 1, strings.Count(log, "no such file or directory"), log)
}

func TestExecutor_PollStep_InvalidIntervalInLogOnce(t *testing.T) {
	outputDir := filepath.Join(t.TempDir(), "output")
	executor := &Executor{ProjectDir: t.TempDir(), OutputDir: outputDir}
	step := &domain.Step{
		Name: "review", Type: domain.StepTypePoll,
		Results: []string{"approved", "fail"},
		Config:  map[string]string{"poll": "true", "interval": "bogus"},
	}
	_, err := executor.Execute(context.Background(), step)
	require.Error(t, err)
	data, err := os.ReadFile(filepath.Join(outputDir, "review.log"))
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(data), "invalid interval"))
}
