package grpc

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// RepoSeed pins a repository's state for seeding a container: the commit to
// push and, when HEAD was on a branch at capture time, the branch name to check
// out in the container so in-container git operations see a familiar checkout
// instead of a detached HEAD.
type RepoSeed struct {
	SHA    string
	Branch string
}

// ChildRepoSeed identifies a nested [[repositories]] checkout to push into a
// container: its config name, its path relative to the project root, and its
// pinned state. Nested repos are invisible to the parent repo (their paths are
// gitignored), so each one is pushed separately.
type ChildRepoSeed struct {
	Name string
	Path string
	Seed RepoSeed
}

// captureRepoSeed records dir's current HEAD commit and branch (empty when
// detached). Returns a zero RepoSeed when dir has no resolvable HEAD.
func captureRepoSeed(dir string) RepoSeed {
	sha := gitHEAD(dir)
	if sha == "" {
		return RepoSeed{}
	}
	return RepoSeed{SHA: sha, Branch: gitBranch(dir)}
}

// gitBranch returns the branch dir's HEAD is on, or "" when detached or not a
// repo.
func gitBranch(dir string) string {
	out, err := exec.Command("git", "-C", dir, "symbolic-ref", "--short", "-q", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// childRepoSeeds resolves the project's [[repositories]] entries into push
// seeds, capturing each nested checkout's current state. Entries with no path,
// paths outside the project root (never part of the container copy), or paths
// that don't exist on disk (not cloned yet) are skipped. A declared checkout
// that exists but is not a git repo with a resolvable HEAD is an error: the
// caller must not seed a container that would silently omit it.
func childRepoSeeds(projectDir string) ([]ChildRepoSeed, error) {
	cfg, err := config.Load(projectDir)
	if err != nil {
		return nil, nil // no project config → no declared child repos
	}
	var seeds []ChildRepoSeed
	for _, r := range cfg.Repositories {
		if r.Path == "" {
			continue
		}
		abs := filepath.Join(projectDir, r.Path)
		rel, err := filepath.Rel(projectDir, abs)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			continue
		}
		if _, err := os.Stat(abs); err != nil {
			continue
		}
		seed := nestedRepoSeed(abs)
		if seed.SHA == "" {
			return nil, fmt.Errorf("repository %q at %s exists but is not a git checkout with a resolvable HEAD", r.Name, r.Path)
		}
		seeds = append(seeds, ChildRepoSeed{Name: r.Name, Path: rel, Seed: seed})
	}
	return seeds, nil
}

// applyBaseBranch moves the repositories a --base run selects (repos by name,
// all configured when empty) and their depends_on from their captured HEAD to
// the tip of branch. A project root that is not among them keeps HEAD. See
// host.ResolveBaseBranch for how the branch is resolved. children is not
// modified.
func applyBaseBranch(projectDir, branch string, repos []string, root RepoSeed, children []ChildRepoSeed) (RepoSeed, []ChildRepoSeed, error) {
	commits, err := host.ResolveBaseCommits(projectDir, branch, repos)
	if err != nil {
		return RepoSeed{}, nil, err
	}
	children = slices.Clone(children)
	for _, c := range commits {
		seed := RepoSeed{SHA: c.SHA, Branch: branch}
		if c.Repo.SubPath == "" {
			root = seed
			continue
		}
		for i := range children {
			if children[i].Name == c.Repo.Name {
				children[i].Seed = seed
			}
		}
	}
	return root, children, nil
}

// applyRunBase is applyBaseBranch for a run with a base branch, else
// applyDefaultBase.
func applyRunBase(projectDir, branch string, repos []string, root RepoSeed, children []ChildRepoSeed) (RepoSeed, []ChildRepoSeed, error) {
	if branch == "" {
		return applyDefaultBase(projectDir, repos, root, children)
	}
	return applyBaseBranch(projectDir, branch, repos, root, children)
}

// applyDefaultBase is applyBaseBranch for a run with no base branch: each
// selected or depended-on repository that has a local default branch (main) moves to its tip.
// A repository without one keeps its captured HEAD, and one captured on main
// keeps the commit captured then, whatever lands on main later in the run.
// children is not modified.
func applyDefaultBase(projectDir string, repos []string, root RepoSeed, children []ChildRepoSeed) (RepoSeed, []ChildRepoSeed, error) {
	sel, err := repoSelection(projectDir, repos)
	if err != nil {
		return RepoSeed{}, nil, err
	}
	selected := sel.Seeded()
	children = slices.Clone(children)
	captured := map[string]string{"": root.Branch}
	for _, c := range children {
		captured[c.Name] = c.Seed.Branch
	}
	for _, r := range selected {
		name := r.Name
		if r.SubPath == "" {
			name = ""
		}
		if captured[name] == domain.DefaultBaseBranch {
			continue
		}
		// Without its own .git, git would answer from the enclosing repository.
		if r.SubPath != "" && !hasDotGit(r.Path) {
			continue
		}
		sha, err := host.DefaultBaseCommit(r.Path)
		if err != nil {
			return RepoSeed{}, nil, err
		}
		if sha == "" {
			continue
		}
		seed := RepoSeed{SHA: sha, Branch: domain.DefaultBaseBranch}
		if r.SubPath == "" {
			root = seed
			continue
		}
		for i := range children {
			if children[i].Name == r.Name {
				children[i].Seed = seed
			}
		}
	}
	return root, children, nil
}

// selectedRepos returns the repositories an attempt that selected repos lands
// results in. An unreadable config counts as no [[repositories]].
func selectedRepos(projectDir string, repos []string) ([]resolvedRepo, error) {
	sel, err := repoSelection(projectDir, repos)
	if err != nil {
		return nil, err
	}
	return sel.Extract, nil
}

func repoSelection(projectDir string, repos []string) (*config.RepoSelection, error) {
	cfg, err := config.Load(projectDir)
	if err != nil {
		cfg = nil
	}
	return cfg.SelectRepositories(projectDir, repos)
}

func hasDotGit(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// buildPushSeed is the seed for a container of the project at projectDir: the
// root repository at base and each selected nested checkout at its own pinned
// state. Nil when there is no committed base; the runtime then fails the start
// (CLOCHE-A236) rather than copy the live tree.
func buildPushSeed(projectDir string, base RepoSeed, children []ChildRepoSeed) *ports.PushSeed {
	if base.SHA == "" {
		return nil
	}
	seed := &ports.PushSeed{
		RepoDir: projectDir,
		BaseSHA: base.SHA,
		Branch:  base.Branch,
	}
	for _, c := range children {
		if c.Path == "." || c.Seed.SHA == "" {
			continue
		}
		seed.Nested = append(seed.Nested, ports.PushSeedRepo{
			Path:    filepath.ToSlash(c.Path),
			RepoDir: filepath.Join(projectDir, c.Path),
			BaseSHA: c.Seed.SHA,
			Branch:  c.Seed.Branch,
		})
	}
	return seed
}

// filterChildSeeds returns the subset of children whose Name is in names.
// A nil names slice means "no restriction" and returns children unchanged.
// Names with no matching child are ignored: childRepoSeeds already skips
// configured repos that aren't cloned on disk yet, and unknown names are
// rejected earlier by config.SelectRepositories.
func filterChildSeeds(children []ChildRepoSeed, names []string) []ChildRepoSeed {
	if names == nil {
		return children
	}
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	var out []ChildRepoSeed
	for _, c := range children {
		if want[c.Name] {
			out = append(out, c)
		}
	}
	return out
}

// nestedRepoSeed captures dir's seed state, but only if dir is itself the top
// level of a git repository. A plain directory nested inside a git repo
// resolves rev-parse against the PARENT repo (git walks up), which would
// silently seed the child with the wrong tree — so require an exact toplevel
// match.
func nestedRepoSeed(dir string) RepoSeed {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return RepoSeed{}
	}
	top, err1 := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	abs, err2 := filepath.EvalSymlinks(dir)
	if err1 != nil || err2 != nil || top != abs {
		return RepoSeed{}
	}
	return captureRepoSeed(dir)
}
