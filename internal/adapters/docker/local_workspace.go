package docker

import (
	"context"
	"io/fs"
	"os/exec"
	"sync"
)

var localWorkspaceMu sync.Mutex

// ExtractFromLocalWorkspace runs ExtractResults with a host directory standing
// in for the container's /workspace: docker cp becomes a local copy and docker
// exec runs the command locally with its -C path pointed at workspaceDir. It
// lets integration and BDD tests exercise the real extraction code (git add,
// commit, symlink refusal) without a Docker daemon. Not used in production.
func ExtractFromLocalWorkspace(ctx context.Context, opts ExtractOptions, workspaceDir string) (ExtractResult, error) {
	localWorkspaceMu.Lock()
	defer localWorkspaceMu.Unlock()
	origCp, origExec, origRead := dockerCp, dockerExec, readContainerFile
	defer func() { dockerCp, dockerExec, readContainerFile = origCp, origExec, origRead }()

	dockerCp = func(ctx context.Context, _, dst string) error {
		return exec.CommandContext(ctx, "cp", "-a", workspaceDir+"/.", dst).Run()
	}
	dockerExec = func(ctx context.Context, _ string, cmd ...string) ([]byte, error) {
		args := append([]string(nil), cmd...)
		for i, a := range args {
			if a == "-C" && i+1 < len(args) {
				args[i+1] = workspaceDir
			}
		}
		return exec.CommandContext(ctx, args[0], args[1:]...).Output()
	}
	readContainerFile = func(context.Context, string, string) ([]byte, error) {
		return nil, fs.ErrNotExist // no overrides manifest
	}
	return ExtractResults(ctx, opts)
}
