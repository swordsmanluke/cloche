package grpc_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// A real host run in a long step: forced Shutdown cancels the step, starts
// neither the next step nor the fail-branch cleanup, and a shutdown func
// that waits for host runs (as cloched's does) returns well within its
// bound.
func TestServer_Shutdown_StopsHostRunBeforeNextStep(t *testing.T) {
	dir := t.TempDir()
	store, err := sqlite.NewStore(filepath.Join(dir, "cloche.db"))
	require.NoError(t, err)
	defer store.Close()

	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	// busy records its pid and becomes the sleep (exec), so cancelling the
	// step kills the process the test checks for. A cancelled script step
	// reports timeout; it is wired to unclaim like fail, as cloche stop
	// relies on, so only the shutdown handling keeps unclaim from starting.
	wf := `workflow jgtk {
  host {}
  step busy {
    run = "echo $$ > busy.pid; exec sleep 30"
    results = [success, fail, timeout]
  }
  step stage {
    run = "touch stage.started"
    results = [success, fail]
  }
  step unclaim {
    run = "touch unclaim.started"
    results = [success, fail]
  }
  busy:success -> stage
  busy:fail -> unclaim
  busy:timeout -> unclaim
  stage:success -> done
  stage:fail -> unclaim
  unclaim:success -> abort
  unclaim:fail -> abort
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "jgtk.cloche"), []byte(wf), 0o644))

	srv := server.NewClocheServerWithCaptures(store, store, nil, "")
	srv.SetTaskStore(store)
	waited := make(chan []string, 1)
	srv.SetShutdownFunc(func() { waited <- srv.WaitHostRuns(10 * time.Second) })

	resp, err := srv.RunWorkflow(context.Background(), &pb.RunWorkflowRequest{WorkflowName: "jgtk", ProjectDir: dir})
	require.NoError(t, err)
	pidFile := filepath.Join(dir, "busy.pid")
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(pidFile)
		return err == nil && strings.TrimSpace(string(b)) != ""
	}, 10*time.Second, 20*time.Millisecond, "busy step did not start")

	start := time.Now()
	sresp, err := srv.Shutdown(context.Background(), &pb.ShutdownRequest{Force: true})
	require.NoError(t, err)
	assert.Equal(t, []string{resp.RunId}, sresp.GetCancelledRunIds())

	select {
	case left := <-waited:
		assert.Empty(t, left, "host run still active after shutdown wait")
	case <-time.After(15 * time.Second):
		t.Fatal("shutdown func did not return")
	}
	assert.Less(t, time.Since(start), 5*time.Second, "cancelled run took too long to finish")

	pid, _ := os.ReadFile(pidFile)
	_, statErr := os.Stat(filepath.Join("/proc", strings.TrimSpace(string(pid))))
	assert.True(t, os.IsNotExist(statErr), "busy step's process %s is still alive", strings.TrimSpace(string(pid)))
	assert.NoFileExists(t, filepath.Join(dir, "stage.started"), "next step started after shutdown")
	assert.NoFileExists(t, filepath.Join(dir, "unclaim.started"), "cleanup step started after shutdown")

	run, err := store.GetRun(context.Background(), resp.RunId)
	require.NoError(t, err)
	assert.Contains(t, []domain.RunState{domain.RunStateCancelled, domain.RunStateFailed}, run.State)

	// A host run dispatched after shutdown began starts no step at all.
	_, err = srv.RunWorkflow(context.Background(), &pb.RunWorkflowRequest{WorkflowName: "jgtk", ProjectDir: dir})
	require.NoError(t, err)
	assert.Empty(t, srv.WaitHostRuns(5*time.Second))
	assert.NoFileExists(t, filepath.Join(dir, "stage.started"))
	b, _ := os.ReadFile(pidFile)
	assert.Equal(t, string(pid), string(b), "a run started after shutdown ran its first step")
}
