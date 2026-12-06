package docker

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// Push-seeded workspace (git transport 4, CLOCHE-A236).
//
// A container's /workspace is seeded by pushing the run's base commit from the
// host into a repository initialised inside the container, instead of copying a
// host checkout. Only the tip's commit, trees and blobs cross; the container
// holds no older history and none of another run's objects (G8). If the push
// fails, the run fails: there is no fallback to copying the live tree.
//
// Tracked paths hidden by .clocheignore, ExcludePaths or CopyOnly cannot be
// filtered out of a push, so for a repository that has any, a seed commit is
// pushed instead of the base: the base tree minus those paths, with the base
// commit's own parents (cut off by the shallow mark), so the excluded blobs
// never reach the container. Its HEAD is then that synthetic commit.

// workspaceDir is where the project lives in the container.
const workspaceDir = "/workspace"

// SeedTransport is how the host reaches a started container to seed it. The
// production implementation is docker exec; tests substitute a local directory
// (a real git repository) or a transport whose push fails.
type SeedTransport interface {
	// Exec runs argv inside the container as user ("" = the image default)
	// and returns its combined output.
	Exec(ctx context.Context, user string, argv ...string) ([]byte, error)
	// PushURL is the git remote that receives a push into the repository at
	// dir inside the container, as an ext:: URL. %s stands for the git
	// service name (receive-pack), filled in by git.
	PushURL(dir string) string
}

// dockerSeedTransport reaches a container through docker exec stdio: no new
// port, no auth, no change to the cloche-agent binary baked into images.
type dockerSeedTransport struct{ containerID string }

func (t dockerSeedTransport) Exec(ctx context.Context, user string, argv ...string) ([]byte, error) {
	args := []string{"exec"}
	if user != "" {
		args = append(args, "-u", user)
	}
	args = append(args, t.containerID)
	args = append(args, argv...)
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

func (t dockerSeedTransport) PushURL(dir string) string {
	return seedPushURL(fmt.Sprintf("docker exec -i -u agent %s git", t.containerID), dir)
}

// seedPushURL builds the ext:: remote that runs "<gitCmd> [-c ...] %s <dir>" on
// the receiving side. The receiver accepts a push into its checked-out (still
// unborn) branch and the shallow boundary the pushed tip carries.
func seedPushURL(gitCmd, dir string) string {
	return fmt.Sprintf("ext::%s -c safe.directory=* -c receive.denyCurrentBranch=ignore -c receive.shallowUpdate=true %%s %s", gitCmd, dir)
}

// PathFilter reports whether a project-relative slash path (a tracked file) is
// kept out of the container's workspace.
type PathFilter func(rel string) bool

// SeedFilter builds the run's tracked-path filter from the project's
// .clocheignore, the repos the attempt left out (ExcludePaths) and the
// copy-only limit (CopyOnly). It reads .clocheignore from cfg.ProjectDir.
func SeedFilter(cfg ports.ContainerConfig) (PathFilter, error) {
	patterns, err := parseClocheignore(cfg.ProjectDir)
	if err != nil {
		return nil, fmt.Errorf("parsing .clocheignore: %w", err)
	}
	patterns = append(patterns, excludePatterns(cfg.ExcludePaths)...)
	keep := make([]string, 0, len(cfg.CopyOnly))
	for _, k := range cfg.CopyOnly {
		if k = strings.Trim(path.Clean(filepath.ToSlash(k)), "/"); k != "" && k != "." {
			keep = append(keep, k)
		}
	}
	limited := len(cfg.CopyOnly) > 0
	return func(rel string) bool {
		if excludedFromCopy(patterns, rel) {
			return true
		}
		if !limited {
			return false
		}
		for _, k := range keep {
			if rel == k || strings.HasPrefix(rel, k+"/") {
				return false
			}
		}
		return true
	}, nil
}

// SeedWorkspace seeds /workspace in a started container from seed: init as the
// agent user, push the base commit (or a seed commit without the paths filter
// hides) from a throwaway scoped repo (alternates to the live object store, a
// shallow file naming the pushed tip), check it out. Each nested repository
// gets the same in its own directory. Any failure is returned; the caller
// fails the run (CLOCHE-A236).
func SeedWorkspace(ctx context.Context, t SeedTransport, seed ports.PushSeed, filter PathFilter) error {
	if seed.RepoDir == "" || seed.BaseSHA == "" {
		return fmt.Errorf("seeding workspace: no base commit to push (CLOCHE-A236: a run requires a committed base)")
	}
	// docker creates the parents of the .cloche/runs/<run> bind mount as root,
	// and an image's /workspace need not be the agent's: hand just those
	// directories over (not recursively, except the mount's own tree) so git
	// can run as the agent user.
	prep := WorkspacePrepScript
	if out, err := t.Exec(ctx, "root", "sh", "-c", prep); err != nil {
		return seedErr("preparing /workspace", out, err)
	}
	repos := []ports.PushSeedRepo{{RepoDir: seed.RepoDir, BaseSHA: seed.BaseSHA, Branch: seed.Branch}}
	repos = append(repos, seed.Nested...)
	for _, r := range repos {
		if r.RepoDir == "" || r.BaseSHA == "" {
			return fmt.Errorf("seeding workspace: nested repository %q has no base commit to push (CLOCHE-A236)", r.Path)
		}
		if err := seedOneRepo(ctx, t, r, filter, seed.FullHistory); err != nil {
			return err
		}
	}
	// The wrapper no longer sweeps /workspace for this cache at start (it ran
	// before the checkout); drop one the checkout brought in.
	if out, err := t.Exec(ctx, "root", "rm", "-rf", "/workspace/.serena"); err != nil {
		return seedErr("removing .serena", out, err)
	}
	return nil
}

// WorkspacePrepScript hands the directories docker creates as root (and an
// image's own /workspace) to the agent user, without walking the checkout. The
// only recursive part is the run directory's bind mount.
const WorkspacePrepScript = `chown agent:agent /workspace` +
	` && { [ ! -d /workspace/.cloche ] || chown agent:agent /workspace/.cloche; }` +
	` && { [ ! -d /workspace/.cloche/runs ] || chown -R agent:agent /workspace/.cloche/runs; }`

// seedOneRepo seeds one repository: r.Path ("" = the project root) under /workspace.
func seedOneRepo(ctx context.Context, t SeedTransport, r ports.PushSeedRepo, filter PathFilter, full bool) error {
	dir := workspaceDir
	prefix := ""
	if p := strings.Trim(path.Clean(r.Path), "/"); p != "" && p != "." {
		dir, prefix = workspaceDir+"/"+p, p+"/"
	}
	branch := r.Branch
	if branch == "" {
		branch = "cloche-base"
	}
	what := "seed push of " + shortSHA(r.BaseSHA)
	if prefix != "" {
		what = "seed push of " + strings.TrimSuffix(prefix, "/") + " at " + shortSHA(r.BaseSHA)
	}

	if out, err := t.Exec(ctx, "agent", "git", "init", "-q", dir); err != nil {
		return seedErr("git init", out, err)
	}
	scoped, err := os.MkdirTemp("", "cloche-seed-")
	if err != nil {
		return fmt.Errorf("seeding workspace: %w", err)
	}
	defer os.RemoveAll(scoped)
	env := hostGitEnv("cloche", "cloche@localhost")
	if err := initScopedRepo(ctx, r.RepoDir, scoped, r.BaseSHA, env); err != nil {
		return fmt.Errorf("seeding workspace: %w", err)
	}
	tip, err := seedTip(ctx, r.RepoDir, scoped, r.BaseSHA, prefix, filter, env)
	if err != nil {
		return fmt.Errorf("seeding workspace: %w", err)
	}
	// The shallow file makes the push send the tip only: no parents, so no
	// history reaches the container. A full-history workflow sends it all.
	if !full {
		if err := os.WriteFile(filepath.Join(scoped, "shallow"), []byte(tip+"\n"), 0o644); err != nil {
			return fmt.Errorf("seeding workspace: writing shallow file: %w", err)
		}
	}
	if _, err := gitOutput(ctx, scoped, env,
		"-c", "protocol.ext.allow=always",
		"push", "--quiet", t.PushURL(dir), tip+":refs/heads/"+branch); err != nil {
		return fmt.Errorf("seeding workspace: %s into the container failed (CLOCHE-A236; the live tree is never copied instead): %w", what, err)
	}
	// -f: HEAD may already be the pushed branch (unborn until now), in which
	// case a plain checkout would leave the tree empty.
	if out, err := t.Exec(ctx, "agent", "git", "-C", dir, "checkout", "-q", "-f", branch); err != nil {
		return seedErr("git checkout", out, err)
	}
	return nil
}

// seedTip returns the commit to push for baseSHA: the base itself when the
// filter hides none of its tracked paths, otherwise a seed commit in the scoped
// repo. prefix is the repository's project-relative directory ("" or "x/"),
// which the filter's paths are relative to.
func seedTip(ctx context.Context, repoDir, scoped, baseSHA, prefix string, filter PathFilter, env []string) (string, error) {
	if filter == nil {
		return baseSHA, nil
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repoDir, "ls-tree", "-r", "-z", "--name-only", baseSHA)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("listing tracked files at %s: %s: %w", shortSHA(baseSHA), strings.TrimSpace(stderr.String()), err)
	}
	var drop strings.Builder
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" && filter(prefix+p) {
			drop.WriteString(p)
			drop.WriteByte(0)
		}
	}
	if drop.Len() == 0 {
		return baseSHA, nil
	}

	// A temporary index: the base tree minus the dropped paths, written as a
	// tree and committed with the base's own parents.
	idx, err := os.CreateTemp("", "cloche-seed-index-")
	if err != nil {
		return "", err
	}
	idx.Close()
	os.Remove(idx.Name()) // git creates it
	defer os.Remove(idx.Name())
	// update-index insists on a work tree even though --force-remove touches
	// none; an empty directory stands in for it.
	empty, err := os.MkdirTemp("", "cloche-seed-tree-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(empty)
	ienv := append(append([]string{}, env...), "GIT_INDEX_FILE="+idx.Name(), "GIT_WORK_TREE="+empty)
	if _, err := gitRunStdin(ctx, scoped, ienv, "", "read-tree", baseSHA); err != nil {
		return "", err
	}
	if _, err := gitRunStdin(ctx, scoped, ienv, drop.String(), "update-index", "--force-remove", "-z", "--stdin"); err != nil {
		return "", err
	}
	tree, err := gitRunStdin(ctx, scoped, ienv, "", "write-tree")
	if err != nil {
		return "", err
	}
	line, err := gitRunStdin(ctx, scoped, env, "", "rev-list", "--parents", "-n", "1", baseSHA)
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", tree}
	for _, parent := range strings.Fields(line)[1:] {
		args = append(args, "-p", parent)
	}
	args = append(args, "-m", "cloche seed: "+baseSHA+" without excluded paths")
	tip, err := gitRunStdin(ctx, scoped, env, "", args...)
	if err != nil {
		return "", err
	}
	return tip, nil
}

// gitRunStdin runs git in dir with stdin and returns its trimmed stdout.
func gitRunStdin(ctx context.Context, dir string, env []string, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin = strings.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %s: %w", args[0], strings.TrimSpace(stderr.String()), err)
	}
	return strings.TrimSpace(string(out)), nil
}

func seedErr(what string, out []byte, err error) error {
	return fmt.Errorf("seeding workspace: %s in the container failed: %s: %w", what, strings.TrimSpace(string(out)), err)
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
