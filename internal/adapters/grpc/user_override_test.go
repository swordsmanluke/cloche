package grpc_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// userProject makes a project dir (with an empty .cloche) and the user
// override dir ~/.config/cloche/<project> under a temp HOME.
func userProject(t *testing.T) (project, user string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	project = filepath.Join(t.TempDir(), "proj")
	user = filepath.Join(home, ".config", "cloche", "proj")
	require.NoError(t, os.MkdirAll(filepath.Join(project, ".cloche"), 0755))
	require.NoError(t, os.MkdirAll(user, 0755))
	return project, user
}

// A host workflow that exists only in the user dir runs, and its step runs a
// script that exists only in the user dir's scripts/.
func TestRunWorkflow_UserOnlyWorkflowAndScript(t *testing.T) {
	project, user := userProject(t)
	marker := filepath.Join(t.TempDir(), "ran")

	require.NoError(t, os.MkdirAll(filepath.Join(user, "scripts"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(user, "scripts", "mark.sh"), []byte("touch "+marker+"\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(user, "mine.cloche"), []byte(`workflow mine {
  host {}
  step work {
    run     = "sh .cloche/scripts/mark.sh"
    results = [success, fail]
  }
  work:success -> done
  work:fail    -> abort
}
`), 0644))

	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	srv := server.NewClocheServerWithCaptures(store, store, nil, "")
	srv.SetTaskStore(store)

	resp, err := srv.RunWorkflow(ctx, &pb.RunWorkflowRequest{ProjectDir: project, WorkflowName: "mine"})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		r, err := store.GetRun(ctx, resp.RunId)
		return err == nil && r.State == domain.RunStateSucceeded
	}, 10*time.Second, 20*time.Millisecond, "the user-only workflow runs to success")
	_, err = os.Stat(marker)
	assert.NoError(t, err, "the user-only script ran")
}

// A project script of the same relative path wins over the user's.
func TestRunWorkflow_ProjectScriptWinsOverUser(t *testing.T) {
	project, user := userProject(t)
	out := filepath.Join(t.TempDir(), "out")
	for dir, who := range map[string]string{filepath.Join(project, ".cloche"): "project", user: "user"} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "scripts"), 0755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "scripts", "who.sh"), []byte("echo "+who+" > "+out+"\n"), 0644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(user, "mine.cloche"), []byte(`workflow mine {
  host {}
  step work {
    run     = "sh .cloche/scripts/who.sh"
    results = [success, fail]
  }
  work:success -> done
  work:fail    -> abort
}
`), 0644))

	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	srv := server.NewClocheServerWithCaptures(store, store, nil, "")
	srv.SetTaskStore(store)
	resp, err := srv.RunWorkflow(ctx, &pb.RunWorkflowRequest{ProjectDir: project, WorkflowName: "mine"})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		r, err := store.GetRun(ctx, resp.RunId)
		return err == nil && r.State == domain.RunStateSucceeded
	}, 10*time.Second, 20*time.Millisecond)
	got, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, "project\n", string(got))
}

func TestAgentNameForStep_UserOnlyWorkflow(t *testing.T) {
	project, user := userProject(t)
	require.NoError(t, os.WriteFile(filepath.Join(user, "only.cloche"), []byte(`workflow only {
  step build {
    agent_command = "my-agent"
    prompt = "build"
    results = [success, fail]
  }
  build:success -> done
  build:fail -> abort
}
`), 0644))
	assert.Equal(t, "my-agent", server.AgentNameForStep(project, "only", "build"))
}
