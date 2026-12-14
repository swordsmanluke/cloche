package grpc

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path"
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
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

// containerRunner runs a command in a container as the agent user and returns
// its stdout.
type containerRunner func(ctx context.Context, containerID string, args ...string) ([]byte, error)

func dockerExecRunner(ctx context.Context, containerID string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", append([]string{"exec", "-u", "agent", containerID}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%v: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	return out, nil
}

// containerChangedPaths lists the paths changed in the container's /workspace
// root repository, committed or not.
func containerChangedPaths(ctx context.Context, containerID string) ([]string, error) {
	return changedPathsWith(ctx, containerID, dockerExecRunner)
}

// changedPathsWith merges the uncommitted paths (git status) with those changed
// between the seeded base and HEAD. The seed leaves the base commit as the
// root repository's shallow boundary (.git/shallow), which commits made in the
// container cannot move, so it identifies the base even after the branch
// advanced. An unreadable base or a failing listing is an error: a shorter
// list would let a dropped edit through.
func changedPathsWith(ctx context.Context, containerID string, run containerRunner) ([]string, error) {
	git := []string{"git", "-c", "safe.directory=*", "-C", "/workspace"}
	cmd := func(args ...string) []string { return append(append([]string{}, git...), args...) }

	statusOut, err := run(ctx, containerID, cmd("status", "--porcelain", "-z", "--untracked-files=all")...)
	if err != nil {
		return nil, fmt.Errorf("git status in container %s: %w", containerID, err)
	}
	// A deepened workspace (git_history = "full") has no shallow file; the
	// deepening recorded the base in a ref instead.
	var base string
	if ref, refErr := run(ctx, containerID, cmd("rev-parse", "--verify", "--quiet", docker.BaseRef)...); refErr == nil {
		base = strings.TrimSpace(string(ref))
	} else {
		shallow, err := run(ctx, containerID, "cat", "/workspace/.git/shallow")
		if err != nil {
			return nil, fmt.Errorf("reading the seeded base of container %s: %w", containerID, err)
		}
		base = strings.TrimSpace(strings.SplitN(strings.TrimSpace(string(shallow)), "\n", 2)[0])
	}
	if base == "" {
		return nil, fmt.Errorf("reading the seeded base of container %s: no base commit recorded", containerID)
	}
	diffOut, err := run(ctx, containerID, cmd("diff", "--name-only", "-z", "--no-renames", base, "HEAD")...)
	if err != nil {
		return nil, fmt.Errorf("git diff %s..HEAD in container %s: %w", base, containerID, err)
	}
	return mergePaths(parsePorcelainZ(string(statusOut)), parseNameOnlyZ(diffOut)), nil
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

// parseNameOnlyZ extracts the paths from `git diff --name-only -z` output.
func parseNameOnlyZ(out []byte) []string {
	var paths []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			paths = append(paths, f)
		}
	}
	return paths
}

// mergePaths concatenates lists, dropping duplicates and keeping first-seen order.
func mergePaths(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range lists {
		for _, p := range l {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}
