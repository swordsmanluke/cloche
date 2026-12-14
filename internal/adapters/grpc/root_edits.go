package grpc

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path"
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/config"
)

// daemonGeneratedPaths are created in the container's /workspace by the daemon
// itself, so they are never the agent's edits even when the project does not
// gitignore them.
var daemonGeneratedPaths = []string{".cloche/output", ".cloche/runs"}

func underAny(p string, dirs []string) bool {
	for _, s := range dirs {
		if p == s || strings.HasPrefix(p, s+"/") {
			return true
		}
	}
	return false
}

// unselectedRootEdits returns the changed container paths (relative to
// /workspace) that no extraction will publish: those outside every selected
// repo when the wrapper root is not itself selected. Direct runs and runs that
// select the root publish it, so they get none. Sorted, without duplicates.
func unselectedRootEdits(changed []string, sel *config.RepoSelection) []string {
	if sel == nil {
		return nil
	}
	var subs []string
	for _, r := range sel.Extract {
		if r.SubPath == "" {
			return nil // the root publishes its own branch
		}
		subs = append(subs, path.Clean(r.SubPath))
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range changed {
		p = path.Clean(p)
		if !underAny(p, subs) && !underAny(p, daemonGeneratedPaths) && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// unselectedRootEditsError is the refusal naming the dropped paths, or nil.
func unselectedRootEditsError(containerID string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	return fmt.Errorf("container %s changed paths outside the selected repos, which no branch would hold: %s; only edits inside the repos selected by `repos` are published", containerID, strings.Join(paths, ", "))
}

// containerChangedPaths lists the paths git reports changed in the container's
// /workspace root repository.
func containerChangedPaths(ctx context.Context, containerID string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "docker", "exec", "-u", "agent", containerID,
		"git", "-c", "safe.directory=*", "-C", "/workspace", "status", "--porcelain", "-z", "--untracked-files=all")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git status in container %s: %v: %s", containerID, err, bytes.TrimSpace(stderr.Bytes()))
	}
	return parsePorcelainZ(string(out)), nil
}

// parsePorcelainZ extracts the paths from `git status --porcelain -z` output.
// A rename or copy entry is followed by a field holding its source, which is
// consumed. Fields too short to hold "XY path" are skipped.
func parsePorcelainZ(out string) []string {
	var paths []string
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if len(f) < 4 {
			continue
		}
		paths = append(paths, f[3:])
		if f[0] == 'R' || f[0] == 'C' { // the next field is the rename's source
			i++
		}
	}
	return paths
}
