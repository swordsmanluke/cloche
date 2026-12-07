package docker

import (
	"context"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// In-place deepening (git transport 5, CLOCHE-A237).
//
// Every workspace is seeded shallow. A workflow with git_history = "full"
// deepens it: the base commit's parents (and so all their ancestors) are pushed
// from a per-run scoped repository, which sees only the base's history in the
// host object store, never another run's objects (G8), and then the shallow
// marker is removed so the container's git follows the new parent links. The
// working tree, the index and the commits made in the container are untouched.
// With a seed commit (paths hidden by .clocheignore etc.) the pushed parents
// are the seed commit's own parents, so history attaches to it as well.

// historyRef is the ref the first parent's history is pushed to. Extra parents
// of a merge base go to historyRef-2, historyRef-3, ... (a ref cannot be both a
// file and a directory, so they are not nested under historyRef).
const historyRef = "refs/cloche/history"

// Deepener is the production ports.Deepener: it deepens /workspace of a
// running container through docker exec.
type Deepener struct{}

// Deepen deepens the container's workspace (and each nested repository) in
// place.
func (Deepener) Deepen(ctx context.Context, containerID string, seed *ports.PushSeed) error {
	if seed == nil {
		return fmt.Errorf("deepening workspace: no seed describing the base commit to deepen from")
	}
	return DeepenWorkspace(ctx, dockerSeedTransport{containerID}, *seed)
}

// DeepenWorkspace deepens the repository at /workspace of the container behind
// t, and each of seed's nested repositories in its own directory. Any failure
// is returned and fails the run.
func DeepenWorkspace(ctx context.Context, t SeedTransport, seed ports.PushSeed) error {
	repos := []ports.PushSeedRepo{{RepoDir: seed.RepoDir, BaseSHA: seed.BaseSHA}}
	repos = append(repos, seed.Nested...)
	for _, r := range repos {
		if r.RepoDir == "" || r.BaseSHA == "" {
			return fmt.Errorf("deepening workspace: repository %q has no base commit to deepen from", r.Path)
		}
	}
	for _, r := range repos {
		if err := deepenOneRepo(ctx, t, r); err != nil {
			return err
		}
	}
	return nil
}

// hideRefsForPush makes the receiving git advertise no refs. Otherwise the
// sender would take the container's tip as already held, along with everything
// behind it, and leave out exactly the ancestors this push exists to bring in.
func hideRefsForPush(url string) string {
	return strings.Replace(url, " %s ", " -c receive.hideRefs=refs/heads -c receive.hideRefs=refs/tags %s ", 1)
}

func deepenOneRepo(ctx context.Context, t SeedTransport, r ports.PushSeedRepo) error {
	dir := workspaceDir
	label := shortSHA(r.BaseSHA)
	if p := strings.Trim(path.Clean(r.Path), "/"); p != "" && p != "." {
		dir = workspaceDir + "/" + p
		label = p + " at " + label
	}
	env := hostGitEnv("cloche", "cloche@localhost")
	scoped, err := os.MkdirTemp("", "cloche-deepen-")
	if err != nil {
		return fmt.Errorf("deepening workspace: %w", err)
	}
	defer os.RemoveAll(scoped)
	if err := initScopedRepo(ctx, r.RepoDir, scoped, r.BaseSHA, env); err != nil {
		return fmt.Errorf("deepening workspace: %w", err)
	}
	// The scoped repo has no shallow file (it is created without one), so the
	// push sends every ancestor of the parents.
	out, err := gitOutput(ctx, scoped, env, "rev-list", "--parents", "-n", "1", r.BaseSHA)
	if err != nil {
		return fmt.Errorf("deepening workspace: reading parents of %s: %w", label, err)
	}
	parents := strings.Fields(out)
	if len(parents) > 1 {
		parents = parents[1:]
	} else {
		parents = nil // a root commit: nothing older to bring in
	}
	if len(parents) > 0 {
		args := []string{"-c", "protocol.ext.allow=always", "push", "--quiet", hideRefsForPush(t.PushURL(dir))}
		for i, p := range parents {
			ref := historyRef
			if i > 0 {
				ref = fmt.Sprintf("%s-%d", historyRef, i+1)
			}
			args = append(args, p+":"+ref)
		}
		if _, err := gitOutput(ctx, scoped, env, args...); err != nil {
			return fmt.Errorf("deepening workspace: pushing the history of %s into the container failed: %w", label, err)
		}
	}
	if o, err := t.Exec(ctx, "agent", "rm", "-f", dir+"/.git/shallow"); err != nil {
		return seedErr("removing .git/shallow of "+label, o, err)
	}
	return nil
}
