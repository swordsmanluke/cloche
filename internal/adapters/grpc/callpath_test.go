package grpc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/host"
)

// A host caller's poll step and the same-named poll step of the workflow it
// calls keep their own session, record and log.
func TestCallPath_SameNamedPollStepsStaySeparate(t *testing.T) {
	dir := t.TempDir()
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	poll := func(script string) *domain.Step {
		return &domain.Step{Name: "wait", Type: domain.StepTypePoll, Results: []string{"success", "fail"},
			Config: map[string]string{"poll": script, "interval": "10ms"}}
	}
	logDir := filepath.Join(dir, ".cloche", "logs", "task", "att")
	exec := &host.Executor{ProjectDir: dir, Store: store, PollStore: store, PollCoord: host.NewPollCoordinator(),
		OutputDir: logDir, HostRunID: "run"}

	outerCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	innerCtx := engine.WithCall(outerCtx, "consult")
	results := make(chan string, 2)
	start := func(ctx context.Context, marker string) {
		step := poll("echo " + marker + "; [ -f " + marker + " ] && echo CLOCHE_RESULT:success; true")
		go func() {
			res, err := exec.Execute(ctx, step)
			assert.NoError(t, err)
			results <- marker + "=" + res.Result
		}()
	}
	start(outerCtx, "outer")
	start(innerCtx, "inner")

	require.Eventually(t, func() bool {
		polls, err := store.ListPolls(context.Background(), "run")
		return err == nil && len(polls) == 2
	}, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, 2, exec.PollCoord.SessionCount())

	require.NoError(t, os.WriteFile(filepath.Join(dir, "inner"), nil, 0o644))
	assert.Equal(t, "inner=success", <-results)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "outer"), nil, 0o644))
	assert.Equal(t, "outer=success", <-results)

	for path, want := range map[string]string{"wait.log": "outer", "consult/wait.log": "inner"} {
		data, err := os.ReadFile(filepath.Join(logDir, path))
		require.NoError(t, err)
		assert.Contains(t, string(data), want)
		assert.NotContains(t, string(data), map[string]string{"outer": "inner", "inner": "outer"}[want])
	}
}

// A call that leads back into itself is not followed, so the derived timeout
// stays finite.
func TestWorkflowStepTimeout_NestedAndRecursiveCalls(t *testing.T) {
	call := func(name, target string) *domain.Step {
		return &domain.Step{Name: name, Type: domain.StepTypeWorkflow, Config: map[string]string{"workflow_name": target}}
	}
	script := &domain.Step{Name: "s", Type: domain.StepTypeScript, Config: map[string]string{"timeout": "2h"}}
	wfs := map[string]*domain.Workflow{
		"a": {Name: "a", Steps: map[string]*domain.Step{"b": call("b", "b")}},
		"b": {Name: "b", Steps: map[string]*domain.Step{"s": script, "again": call("again", "a")}},
	}
	de := NewDaemonExecutor(DaemonExecutorConfig{AllWFs: wfs})

	d, ok := de.WorkflowStepTimeout(context.Background(), call("top", "a"))
	require.True(t, ok)
	// a → b (2h + the call back, which counts as a plain step).
	assert.Equal(t, 2*time.Hour+engine.DefaultStepTimeout+2*domain.WorkflowStepTimeoutOverhead, d)
}
