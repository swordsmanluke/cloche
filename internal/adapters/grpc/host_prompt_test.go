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
	"github.com/swordsmanluke/cloche/internal/adapters/local"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/runcontext"
	"google.golang.org/grpc/metadata"
)

// `cloche run <host workflow> --prompt` stores the text where host agent steps
// read the user request; without --prompt nothing is written.
func TestServer_RunWorkflow_HostWorkflowStoresPrompt(t *testing.T) {
	for _, tc := range []struct{ name, prompt string }{{"with prompt", "design the landing page"}, {"without", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := sqlite.NewStore(":memory:")
			require.NoError(t, err)
			defer store.Close()

			dir := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0755))
			wf := "workflow hostwf {\n  host {}\n  step go {\n    run = \"echo hi\"\n    results = [success]\n  }\n  go:success -> done\n}\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "host.cloche"), []byte(wf), 0644))

			srv := server.NewClocheServerWithCaptures(store, store, local.NewRuntime("sh"), "")
			resp, err := srv.RunWorkflow(context.Background(), &pb.RunWorkflowRequest{
				WorkflowName: "hostwf", ProjectDir: dir, IssueId: "task-1", Prompt: tc.prompt,
			})
			require.NoError(t, err)

			data, readErr := os.ReadFile(runcontext.RequestPath(dir, "task-1"))
			if tc.prompt == "" {
				assert.True(t, os.IsNotExist(readErr), "no request file without --prompt")
			} else {
				require.NoError(t, readErr)
				assert.Equal(t, tc.prompt, string(data))
			}
			// Let the background run finish before the temp dir is removed.
			require.Eventually(t, func() bool {
				r, err := store.GetRun(context.Background(), resp.RunId)
				return err == nil && r.State != domain.RunStatePending && r.State != domain.RunStateRunning
			}, 10*time.Second, 20*time.Millisecond)
		})
	}
}

// A rerun of the same task ID without --prompt must not inherit the earlier
// run's request.
func TestServer_RunWorkflow_HostWorkflowRerunWithoutPromptClearsRequest(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0755))
	wf := "workflow hostwf {\n  host {}\n  step go {\n    run = \"echo hi\"\n    results = [success]\n  }\n  go:success -> done\n}\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "host.cloche"), []byte(wf), 0644))

	srv := server.NewClocheServerWithCaptures(store, store, local.NewRuntime("sh"), "")
	for _, prompt := range []string{"first prompt", ""} {
		resp, err := srv.RunWorkflow(context.Background(), &pb.RunWorkflowRequest{
			WorkflowName: "hostwf", ProjectDir: dir, IssueId: "task-1", Prompt: prompt,
		})
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			r, err := store.GetRun(context.Background(), resp.RunId)
			return err == nil && r.State != domain.RunStatePending && r.State != domain.RunStateRunning
		}, 10*time.Second, 20*time.Millisecond)
	}
	_, readErr := os.ReadFile(runcontext.RequestPath(dir, "task-1"))
	assert.True(t, os.IsNotExist(readErr), "stale request.txt must be removed")
}

// A host run started from inside another host step carries the parent's attempt
// ID. Without --prompt it must leave the parent's request.txt alone; with one it
// still overwrites it.
func TestServer_RunWorkflow_NestedHostRunKeepsParentRequest(t *testing.T) {
	for _, tc := range []struct {
		name, prompt, want string
		nested             bool
		keeps              bool
	}{
		{"nested empty prompt keeps request", "", "parent request", true, true},
		{"nested prompt overwrites request", "new", "new", true, true},
		{"top-level run cleans up on success", "", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := sqlite.NewStore(":memory:")
			require.NoError(t, err)
			defer store.Close()

			dir := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0755))
			wf := "workflow hostwf {\n  host {}\n  step go {\n    run = \"echo hi\"\n    results = [success]\n  }\n  go:success -> done\n}\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "host.cloche"), []byte(wf), 0644))
			require.NoError(t, runcontext.WriteRequest(dir, "task-1", "parent request"))

			srv := server.NewClocheServerWithCaptures(store, store, local.NewRuntime("sh"), "")
			ctx := context.Background()
			if tc.nested {
				ctx = metadata.NewIncomingContext(ctx, metadata.Pairs(host.AttemptIDMetadataKey, "att-parent"))
			}
			resp, err := srv.RunWorkflow(ctx, &pb.RunWorkflowRequest{
				WorkflowName: "hostwf", ProjectDir: dir, IssueId: "task-1", Prompt: tc.prompt,
			})
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				r, err := store.GetRun(context.Background(), resp.RunId)
				return err == nil && r.State == domain.RunStateSucceeded
			}, 10*time.Second, 20*time.Millisecond)
			// The run state is recorded before cleanup; wait for the runner
			// goroutine itself to finish.
			require.Eventually(t, func() bool { return !srv.HasActiveHostRun(resp.RunId) },
				10*time.Second, 20*time.Millisecond)

			got, err := os.ReadFile(runcontext.RequestPath(dir, "task-1"))
			if tc.keeps {
				require.NoError(t, err)
				assert.Equal(t, tc.want, string(got))
			} else {
				assert.True(t, os.IsNotExist(err), "request.txt should be cleaned up, err=%v", err)
			}
		})
	}
}
