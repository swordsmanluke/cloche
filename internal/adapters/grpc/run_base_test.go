package grpc

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/local"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// A container run records --base on its task: only the --repos selection needs
// the branch, an --issue task is overwritten, and a run without --base keeps
// the stored value.
func TestServer_RunWorkflow_RecordsBaseBranchForContainerRuns(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	dir := t.TempDir()
	writeRepoConfig(t, dir, "[[repositories]]\nname = \"api\"\npath = \"api\"\n\n[[repositories]]\nname = \"web\"\npath = \"web\"\n")
	for _, repo := range []string{"api", "web"} {
		initGitRepo(t, filepath.Join(dir, repo))
	}
	for _, branch := range []string{"feature/a", "feature/b"} {
		gitCmd(t, filepath.Join(dir, "api"), "branch", branch)
	}

	srv := NewClocheServerWithCaptures(store, store, local.NewRuntime("sh"), "")
	srv.SetTaskStore(store)

	run := func(issue, base string) string {
		resp, err := srv.RunWorkflow(ctx, &pb.RunWorkflowRequest{
			WorkflowName: "test", ProjectDir: dir, Repos: []string{"api"}, IssueId: issue, BaseBranch: base,
		})
		require.NoError(t, err)
		// The launch runs in the background; let it end before cleanup.
		require.Eventually(t, func() bool {
			r, err := store.GetRunByAttempt(ctx, resp.AttemptId, resp.RunId)
			return err == nil && r.State != domain.RunStatePending && r.State != domain.RunStateRunning
		}, 10*time.Second, 10*time.Millisecond)
		return resp.TaskId
	}
	storedBase := func(taskID string) string {
		task, err := store.GetTask(ctx, taskID)
		require.NoError(t, err)
		return task.BaseBranch
	}

	taskID := run("", "feature/a")
	assert.Equal(t, "feature/a", storedBase(taskID))
	run(taskID, "feature/b")
	assert.Equal(t, "feature/b", storedBase(taskID))
	run(taskID, "")
	assert.Equal(t, "feature/b", storedBase(taskID))
}

// A --base the server cannot use is refused before any task, attempt or run
// exists: a branch that is missing, one that names an option, and one missing
// from one of the repositories the run selects.
func TestServer_RunWorkflow_RefusesAnUnusableBaseBranch(t *testing.T) {
	cases := []struct {
		name    string
		repos   []string // configured [[repositories]], none for a plain project
		onlyIn  string   // the repository that has the branch
		base    string
		wantErr []string
	}{
		{name: "no such branch", base: "release/9.x", wantErr: []string{"release/9.x"}},
		{name: "a branch named like an option", base: "-release", wantErr: []string{"-release"}},
		{name: "missing in one repository", repos: []string{"api", "web"}, onlyIn: "api", base: "feature/a",
			wantErr: []string{"feature/a", `repository "web"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store, err := sqlite.NewStore(":memory:")
			require.NoError(t, err)
			defer store.Close()

			dir := t.TempDir()
			if len(tc.repos) == 0 {
				initGitRepo(t, dir)
			} else {
				cfg := ""
				for _, r := range tc.repos {
					cfg += "[[repositories]]\nname = \"" + r + "\"\npath = \"" + r + "\"\n\n"
					initGitRepo(t, filepath.Join(dir, r))
				}
				writeRepoConfig(t, dir, cfg)
				gitCmd(t, filepath.Join(dir, tc.onlyIn), "branch", tc.base)
			}

			srv := NewClocheServerWithCaptures(store, store, local.NewRuntime("sh"), "")
			srv.SetTaskStore(store)
			_, err = srv.RunWorkflow(ctx, &pb.RunWorkflowRequest{WorkflowName: "test", ProjectDir: dir, BaseBranch: tc.base})

			require.Error(t, err)
			for _, want := range tc.wantErr {
				assert.Contains(t, err.Error(), want)
			}
			tasks, err := store.ListTasks(ctx, "")
			require.NoError(t, err)
			assert.Empty(t, tasks)
			runs, err := store.ListRunsFiltered(ctx, domain.RunListFilter{})
			require.NoError(t, err)
			assert.Empty(t, runs)
		})
	}
}
