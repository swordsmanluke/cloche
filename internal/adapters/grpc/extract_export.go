package grpc

import (
	"context"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// PrepareRunBranchesForTest runs the daemon's start-of-run branch creation
// (prepareExtractWorktrees) for one container id, as the executor does when a
// container workflow first runs: it creates cloche/<attempt>-<id> at the base
// as a ref only and writes the child_branch KV keys. For integration and BDD
// tests; not used in production.
func PrepareRunBranchesForTest(ctx context.Context, store ports.RunStore, projectDir, taskID, attemptID string, wf *domain.Workflow) error {
	d := &DaemonExecutor{
		store:      store,
		projectDir: projectDir,
		taskID:     taskID,
		attemptID:  attemptID,
		worktrees:  make(map[string][]repoWorktree),
	}
	return d.prepareExtractWorktrees(ctx, "bdd", wf)
}
