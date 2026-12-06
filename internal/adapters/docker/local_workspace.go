package docker

import (
	"context"
	"os"
	"path/filepath"
	"sync"
)

// LocalDockerScript stands in for the `docker` CLI by running `docker exec`
// commands on the host. The container's /workspace is rewritten to
// $FAKE_WS_<container id> (non-alphanumerics in the id become "_"), falling back
// to $FAKE_WS, and /etc/cloche to $FAKE_ETC (a missing directory means no
// overrides manifest). Every call is appended to $FAKE_DOCKER_LOG when set.
// Anything but exec, such as docker cp, is refused. Tests put it first on PATH
// to run the real extraction without a Docker daemon.
const LocalDockerScript = `#!/bin/bash
[ -n "$FAKE_DOCKER_LOG" ] && echo "$*" >> "$FAKE_DOCKER_LOG"
[ "$1" = exec ] || { echo "fake docker: unsupported: $*" >&2; exit 1; }
shift
while [ "$1" = -i ] || [ "$1" = -u ]; do [ "$1" = -u ] && shift; shift; done
cid="$1"; shift
ws_var="FAKE_WS_${cid//[^A-Za-z0-9]/_}"
ws="${!ws_var:-$FAKE_WS}"
args=()
for a in "$@"; do
  a="${a/#\/workspace/$ws}"
  a="${a/#\/etc\/cloche/${FAKE_ETC:-/nonexistent-cloche-etc}}"
  args+=("$a")
done
exec "${args[@]}"
`

var localWorkspaceMu sync.Mutex

// ExtractFromLocalWorkspace runs ExtractResults with a host directory standing
// in for the container's /workspace, reached through LocalDockerScript. It lets
// integration and BDD tests exercise the real extraction code (git commit,
// fetch, symlink refusal) without a Docker daemon. Not used in production.
func ExtractFromLocalWorkspace(ctx context.Context, opts ExtractOptions, workspaceDir string) (ExtractResult, error) {
	localWorkspaceMu.Lock()
	defer localWorkspaceMu.Unlock()
	bin, err := os.MkdirTemp("", "local-docker-")
	if err != nil {
		return ExtractResult{}, err
	}
	defer os.RemoveAll(bin)
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(LocalDockerScript), 0o755); err != nil {
		return ExtractResult{}, err
	}
	for k, v := range map[string]string{
		"PATH":    bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"FAKE_WS": workspaceDir,
	} {
		old, had := os.LookupEnv(k)
		os.Setenv(k, v)
		defer func(k, old string, had bool) {
			if had {
				os.Setenv(k, old)
			} else {
				os.Unsetenv(k)
			}
		}(k, old, had)
	}
	return ExtractResults(ctx, opts)
}
