package grpc

import "context"

// MaterializeProjectSnapshot exposes materializeCleanSnapshot for integration
// and BDD tests: the project at sha (on branch when set) cloned with the given
// git history mode ("shallow" or "full"), with no nested repositories.
func MaterializeProjectSnapshot(ctx context.Context, projectDir, sha, branch, gitHistory string) (string, func(), error) {
	return materializeCleanSnapshot(ctx, projectDir, RepoSeed{SHA: sha, Branch: branch}, nil, gitHistory)
}
