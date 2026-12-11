package docker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// PhaseTiming is the wall time of one extraction phase. The fetch path logs
// them so an operator can see that cost follows the size of the change.
type PhaseTiming struct {
	Phase string
	Took  time.Duration
}

// PrepareExtractBranch creates opts.Branch at opts.BaseSHA as a ref only. It
// pins the base against gc and gives extraction a branch to move; no worktree
// or directory is created (git transport: the daemon owns no checkout).
// opts.TargetDir is ignored. Fails if the branch already exists.
func PrepareExtractBranch(ctx context.Context, opts PrepareOptions) (ExtractWorktree, error) {
	if opts.ProjectDir == "" {
		return ExtractWorktree{}, fmt.Errorf("ProjectDir is required")
	}
	if opts.BaseSHA == "" {
		return ExtractWorktree{}, fmt.Errorf("BaseSHA is required")
	}
	if opts.Branch == "" {
		return ExtractWorktree{}, fmt.Errorf("Branch is required")
	}
	if err := checkBranchNotExists(ctx, opts.ProjectDir, opts.Branch); err != nil {
		return ExtractWorktree{}, err
	}
	// The all-zero old value makes update-ref fail if the branch appeared since
	// the check above.
	zero := strings.Repeat("0", 40)
	cmd := exec.CommandContext(ctx, "git", "update-ref", "refs/heads/"+opts.Branch, opts.BaseSHA, zero)
	cmd.Dir = opts.ProjectDir
	if out, err := cmd.CombinedOutput(); err != nil {
		return ExtractWorktree{}, fmt.Errorf("git update-ref %s: %s: %w", opts.Branch, bytes.TrimSpace(out), err)
	}
	return ExtractWorktree{Branch: opts.Branch}, nil
}

// extractFetch is the fetch-based extraction (git transport 2):
//
//  1. in the container: git add -A, commit --no-verify (docker exec); when the
//     container's .git is unusable, a throwaway git dir outside /workspace
//     builds the commit instead
//  2. host: git fetch from the container into a per-run scoped bare repo
//  3. validate the tree (drop escaping symlinks and new submodules) and reset
//     untouched overrides
//  4. with LandablePaths set, fail if anything outside them changed
//  5. re-author one commit on the branch tip with the cloche identity
//  6. publish: the live repo fetches that commit and the branch moves by
//     compare-and-swap
//
// Host git only ever reads the scoped repo and the live repo, both
// daemon-owned; the agent's config, hooks and filters are never consulted (G3).
func extractFetch(ctx context.Context, opts ExtractOptions) (ExtractResult, error) {
	if opts.Branch == "" {
		return ExtractResult{}, fmt.Errorf("Branch is required")
	}
	var timings []PhaseTiming
	phaseStart := time.Now()
	phase := func(name string) {
		timings = append(timings, PhaseTiming{Phase: name, Took: time.Since(phaseStart)})
		phaseStart = time.Now()
	}

	name, email := opts.AuthorName, opts.AuthorEmail
	if name == "" {
		name = defaultExtractAuthorName
	}
	if email == "" {
		email = defaultExtractAuthorEmail
	}
	gitEnv := hostGitEnv(name, email)
	workspace := containerWorkspacePath(opts.ContainerSubPath)

	// Read the agent's commit messages before the extraction commit is added.
	containerCommits := containerCommitsFromDocker(ctx, opts.ContainerID, opts.BaseSHA, opts.ContainerSubPath)
	phase("read-container-log")

	// fetchFrom is the git dir in the container the result is fetched from: the
	// workspace itself, or a throwaway dir when its .git cannot be used.
	fetchFrom := workspace
	var cleanupFallback func()
	usedFallback := false
	defer func() {
		if cleanupFallback != nil {
			cleanupFallback()
		}
	}()
	useFallback := func(cause error) error {
		log.Printf("extract: run %s: container .git at %s unusable (%v); building the tree from a throwaway git dir", opts.RunID, workspace, cause)
		dir, cleanup, err := commitWithThrowawayGitDir(ctx, opts, workspace, name, email)
		if cleanup != nil {
			cleanupFallback = cleanup
		}
		if err != nil {
			return fmt.Errorf("container .git unusable (%v) and the fallback failed: %w", cause, err)
		}
		fetchFrom = dir
		usedFallback = true
		return nil
	}
	if err := commitInContainer(ctx, opts, workspace, name, email); err != nil {
		if ferr := useFallback(err); ferr != nil {
			return ExtractResult{}, ferr
		}
	}
	phase("container-commit")

	scoped := opts.ScopedDir
	if scoped == "" {
		d, err := os.MkdirTemp("", "cloche-scoped-")
		if err != nil {
			return ExtractResult{}, fmt.Errorf("creating scoped repo dir: %w", err)
		}
		defer os.RemoveAll(d)
		scoped = d
	}
	if err := initScopedRepo(ctx, opts.RepoDir, scoped, opts.BaseSHA, gitEnv); err != nil {
		return ExtractResult{}, err
	}
	phase("scoped-init")

	if err := fetchContainerHead(ctx, opts, scoped, fetchFrom, gitEnv); err != nil {
		// A repository that commits but cannot be read back (corrupt objects) is
		// as unusable as one that cannot commit.
		if fetchFrom != workspace {
			return ExtractResult{}, err
		}
		if ferr := useFallback(err); ferr != nil {
			return ExtractResult{}, ferr
		}
		if err := fetchContainerHead(ctx, opts, scoped, fetchFrom, gitEnv); err != nil {
			return ExtractResult{}, err
		}
	}
	phase("fetch")

	tree, err := gitOutput(ctx, scoped, gitEnv, "rev-parse", "--verify", "refs/cloche/result^{tree}")
	if err != nil {
		return ExtractResult{}, fmt.Errorf("reading fetched tree: %w", err)
	}
	if usedFallback {
		// The throwaway commit has no parent and holds only the checked-out
		// files: paths outside the sparse cone must not be recorded deleted.
		tree, err = restoreOutsideCone(ctx, opts, workspace, scoped, gitEnv, tree)
		if err != nil {
			return ExtractResult{}, err
		}
	}
	tree, refused, err := validateTree(ctx, scoped, gitEnv, opts.BaseSHA, tree)
	if err != nil {
		return ExtractResult{}, err
	}
	tree, err = resetUntouchedOverrides(ctx, opts, scoped, gitEnv, tree)
	if err != nil {
		return ExtractResult{}, err
	}
	if err := checkLanding(ctx, opts, scoped, gitEnv, tree, refused); err != nil {
		return ExtractResult{}, err
	}
	phase("validate")

	tip, err := gitOutput(ctx, opts.RepoDir, gitEnv, "rev-parse", "--verify", "refs/heads/"+opts.Branch)
	if err != nil {
		return ExtractResult{}, fmt.Errorf("branch %q does not exist in %s: %w", opts.Branch, opts.RepoDir, err)
	}
	// The live repo is read for the tip only; the commit is built in the scoped
	// repo, whose alternates reach the live object store.
	msg := buildCommitMessageFor(ctx, scoped, gitEnv, []string{"diff", opts.BaseSHA, tree},
		opts.RunID, opts.WorkflowName, opts.Result, containerCommits)
	commit, err := commitTree(ctx, scoped, gitEnv, tree, tip, msg)
	if err != nil {
		return ExtractResult{}, err
	}
	phase("re-author")

	commit, err = publishCommit(ctx, opts, scoped, commit, tip, msg, gitEnv)
	if err != nil {
		return ExtractResult{}, err
	}
	phase("publish")

	var parts []string
	for _, t := range timings {
		parts = append(parts, fmt.Sprintf("%s=%s", t.Phase, t.Took.Round(time.Millisecond)))
	}
	log.Printf("extract: run %s: branch %s -> %s: phase timings: %s", opts.RunID, opts.Branch, commit[:12], strings.Join(parts, " "))

	return ExtractResult{Branch: opts.Branch, CommitSHA: commit, Refused: refused, Timings: timings}, nil
}

// hostGitEnv is the environment for host-side git: the cloche identity, no
// prompts, and no global or system config.
func hostGitEnv(name, email string) []string {
	return append(os.Environ(),
		"GIT_AUTHOR_NAME="+name, "GIT_AUTHOR_EMAIL="+email,
		"GIT_COMMITTER_NAME="+name, "GIT_COMMITTER_EMAIL="+email,
		"GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1",
	)
}

// commitInContainer stages everything (so a file removed with plain rm is a
// staged deletion) and commits it. --no-verify skips the agent's hooks.
func commitInContainer(ctx context.Context, opts ExtractOptions, workspace, name, email string) error {
	base := []string{"exec", "-u", "agent", opts.ContainerID, "git", "-c", "safe.directory=*", "-C", workspace}
	// workspace must be the root of its own repository: with a missing or damaged
	// .git, git would climb to an enclosing repo (a multi-repo child inside the
	// parent) and commit that one instead.
	cdup, err := exec.CommandContext(ctx, "docker", append(append([]string{}, base...), "rev-parse", "--show-cdup")...).Output()
	if err != nil {
		return fmt.Errorf("container git rev-parse: %w", err)
	}
	if strings.TrimSpace(string(cdup)) != "" {
		return fmt.Errorf("%s is not the root of a git repository in the container", workspace)
	}
	steps := [][]string{
		{"add", "-A"},
		{"-c", "user.name=" + name, "-c", "user.email=" + email, "-c", "commit.gpgsign=false",
			"commit", "--no-verify", "--allow-empty", "-q", "-m", "cloche: extract run " + opts.RunID},
	}
	if len(opts.LandablePaths) > 0 {
		// In a sparse checkout plain `add -A` refuses new files outside the
		// cone; --sparse stages them so the landing check sees every change.
		// git older than 2.34 has no --sparse and its plain add takes them.
		args := append(append([]string{}, base...), "add", "-A", "--sparse")
		if exec.CommandContext(ctx, "docker", args...).Run() == nil {
			steps = steps[1:]
		}
	}
	for _, s := range steps {
		// -c options must precede the subcommand, so splice them after -C.
		args := append(append([]string{}, base...), s...)
		if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("container git %s: %s: %w", strings.Join(s[len(s)-1:], " "), bytes.TrimSpace(out), err)
		}
	}
	return nil
}

// initScopedRepo (re)creates the per-run bare repository: alternates to the
// live object store so it holds no history copy, and one ref at the base.
func initScopedRepo(ctx context.Context, repoDir, scoped, baseSHA string, env []string) error {
	if err := os.RemoveAll(scoped); err != nil {
		return fmt.Errorf("clearing scoped repo: %w", err)
	}
	if err := os.MkdirAll(scoped, 0o755); err != nil {
		return fmt.Errorf("creating scoped repo dir: %w", err)
	}
	if _, err := gitOutput(ctx, scoped, env, "init", "--bare", "-q", scoped); err != nil {
		return fmt.Errorf("git init scoped repo: %w", err)
	}
	objDir, err := gitOutput(ctx, repoDir, env, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return fmt.Errorf("locating live object store: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(scoped, "objects", "info"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(scoped, "objects", "info", "alternates"), []byte(objDir+"\n"), 0o644); err != nil {
		return fmt.Errorf("writing alternates: %w", err)
	}
	if _, err := gitOutput(ctx, scoped, env, "update-ref", "refs/heads/base", baseSHA); err != nil {
		return fmt.Errorf("pinning base in scoped repo: %w", err)
	}
	return nil
}

// fetchContainerHead fetches HEAD of the git repository at gitDir in the
// container into refs/cloche/result of the scoped repo over docker exec.
// Objects are fsck'd on the way in.
func fetchContainerHead(ctx context.Context, opts ExtractOptions, scoped, gitDir string, env []string) error {
	remote := fmt.Sprintf("ext::docker exec -i -u agent %s git -c safe.directory=* %%s %s", opts.ContainerID, gitDir)
	_, err := gitOutput(ctx, scoped, env,
		"-c", "protocol.ext.allow=always", "-c", "fetch.fsckObjects=true", "-c", "transfer.fsckObjects=true",
		"fetch", "--no-tags", "--no-write-fetch-head", remote, "+HEAD:refs/cloche/result")
	if err != nil {
		return fmt.Errorf("fetching result from container %s: %w", opts.ContainerID, err)
	}
	return nil
}

// commitTree writes a commit for tree on top of parent, authored by the cloche
// identity in env, in the repo at dir.
func commitTree(ctx context.Context, dir string, env []string, tree, parent, msg string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "--git-dir", dir, "commit-tree", tree, "-p", parent, "-F", "-")
	cmd.Env = env
	cmd.Stdin = strings.NewReader(msg)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git commit-tree: %s: %w", bytes.TrimSpace(stderr.Bytes()), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// maxPublishAttempts bounds how often publishCommit re-merges onto a branch
// that keeps moving under it.
const maxPublishAttempts = 8

// publishCommit makes the live repo fetch commit from the scoped repo and moves
// the branch to it with a compare-and-swap against builtOn, the tip the commit
// was built on. If another extraction moved the branch meanwhile, the two
// results are merged (three-way, with builtOn as the base) into a new commit on
// the new tip and the swap is retried, so neither result is lost. Overlapping
// edits that cannot merge fail the extraction instead of overwriting the other
// result. Returns the commit the branch now points at.
func publishCommit(ctx context.Context, opts ExtractOptions, scoped, commit, builtOn, msg string, env []string) (string, error) {
	ref := "refs/heads/" + opts.Branch
	for attempt := 0; attempt < maxPublishAttempts; attempt++ {
		release, ferr := fetchIntoLive(ctx, opts, scoped, commit, env)
		if ferr != nil {
			return "", ferr
		}
		_, err := gitOutput(ctx, opts.RepoDir, env, "update-ref", ref, commit, builtOn)
		release()
		if err == nil {
			return commit, nil
		}
		tip, terr := gitOutput(ctx, opts.RepoDir, env, "rev-parse", "--verify", ref)
		if terr != nil || tip == builtOn {
			return "", fmt.Errorf("moving branch %s: %w", opts.Branch, err)
		}
		// Lost the race: merge onto the new tip. Both commits' objects are
		// reachable from the scoped repo (alternates to the live store).
		merged, merr := mergeTrees(ctx, scoped, env, builtOn, tip, commit)
		if merr != nil {
			return "", fmt.Errorf("branch %s was moved by another extraction and the two results conflict: %w", opts.Branch, merr)
		}
		commit, err = commitTree(ctx, scoped, env, merged, tip, msg)
		if err != nil {
			return "", err
		}
		builtOn = tip
		log.Printf("extract: run %s: branch %s moved by a concurrent extraction; merged onto %s", opts.RunID, opts.Branch, tip[:12])
	}
	return "", fmt.Errorf("moving branch %s: gave up after %d concurrent updates", opts.Branch, maxPublishAttempts)
}

// mergeTrees three-way merges the trees of commits ours and theirs against
// base in a temporary index and returns the merged tree. A path both sides
// changed differently is a conflict and an error: it is never resolved by
// picking a side. (read-tree rather than merge-tree --write-tree, which needs
// git 2.40.)
func mergeTrees(ctx context.Context, scoped string, env []string, base, ours, theirs string) (string, error) {
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	idx := filepath.Join(scoped, "cloche-merge-index-"+hex.EncodeToString(rnd[:]))
	defer os.Remove(idx)
	ienv := append(append([]string{}, env...), "GIT_INDEX_FILE="+idx)
	if _, err := gitOutput(ctx, scoped, ienv, "read-tree", "-i", "-m", "--aggressive", base, ours, theirs); err != nil {
		return "", err
	}
	return gitOutput(ctx, scoped, ienv, "write-tree")
}

// fetchIntoLive brings commit from the scoped repo into the live object store.
// The temporary ref is unique per call so parallel extractions into one repo
// do not share it, and only keeps the fetched objects reachable until the
// branch points at them; the returned release func deletes it.
func fetchIntoLive(ctx context.Context, opts ExtractOptions, scoped, commit string, env []string) (release func(), err error) {
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return nil, err
	}
	incoming := "refs/cloche/incoming/" + hex.EncodeToString(rnd[:])
	if _, err := gitOutput(ctx, scoped, env, "update-ref", "refs/cloche/publish", commit); err != nil {
		return nil, fmt.Errorf("staging commit in scoped repo: %w", err)
	}
	if _, err := gitOutput(ctx, opts.RepoDir, env, "-c", "fetch.fsckObjects=true",
		"fetch", "--no-tags", "--no-write-fetch-head", scoped, "+refs/cloche/publish:"+incoming); err != nil {
		return nil, fmt.Errorf("fetching result into %s: %w", opts.RepoDir, err)
	}
	// Failing to delete is harmless: nothing else uses this name.
	return func() { _, _ = gitOutput(ctx, opts.RepoDir, env, "update-ref", "-d", incoming) }, nil
}

// gitOutput runs git in dir and returns trimmed stdout. For a bare scoped repo
// dir is both cwd and implicit git dir.
func gitOutput(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %s: %w", strings.Join(args[:min(len(args), 3)], " "), bytes.TrimSpace(stderr.Bytes()), err)
	}
	return strings.TrimSpace(string(out)), nil
}
