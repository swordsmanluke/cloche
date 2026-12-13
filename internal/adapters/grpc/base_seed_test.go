package grpc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// The seed moves onto the base branch when a container first needs it, then
// stays there: a branch that moves later must not part the container from the
// result branch cut for it.
func TestPinBaseSeed_ResolvesOnceAtFirstUse(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	head := captureRepoSeed(dir)
	d := &DaemonExecutor{projectDir: dir, baseBranch: "feature/a", containerSeed: head}

	// Created after the executor, so only a lookup at first use finds it.
	gitRun(t, dir, "checkout", "-q", "-b", "feature/a")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644))
	gitRun(t, dir, "add", "a.txt")
	gitRun(t, dir, "commit", "-q", "-m", "a")
	tip := gitHEAD(dir)

	require.NoError(t, d.pinBaseSeed(context.Background()))
	assert.Equal(t, RepoSeed{SHA: tip, Branch: "feature/a"}, d.containerSeed)

	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "later")
	require.NoError(t, d.pinBaseSeed(context.Background()))
	assert.Equal(t, tip, d.containerSeed.SHA)
}

func TestPinBaseSeed_MissingBranchIsAnError(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	head := captureRepoSeed(dir)
	d := &DaemonExecutor{projectDir: dir, baseBranch: "feature/gone", containerSeed: head}

	err := d.pinBaseSeed(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), `"feature/gone"`)
}

// With no base branch the seed is local main, else the captured HEAD;
// origin/main does not count.
func TestPinBaseSeed_Default(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	gitRun(t, dir, "checkout", "-q", "-B", "work")
	// Error ignored: git fails for whichever of the two does not exist.
	_ = exec.Command("git", "-C", dir, "branch", "-q", "-D", "main", "master").Run()
	gitRun(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "work")
	head := captureRepoSeed(dir)

	d := &DaemonExecutor{projectDir: dir, containerSeed: head}
	require.NoError(t, d.pinBaseSeed(context.Background()))
	assert.Equal(t, head, d.containerSeed)

	gitRun(t, dir, "branch", "main", "HEAD~1")
	d = &DaemonExecutor{projectDir: dir, containerSeed: head}
	require.NoError(t, d.pinBaseSeed(context.Background()))
	assert.Equal(t, "main", d.containerSeed.Branch)
	assert.NotEqual(t, head.SHA, d.containerSeed.SHA)

}

// branchWithCommit creates branch in dir with one commit of its own on top of
// the current HEAD, and returns to the checked-out branch.
func branchWithCommit(t *testing.T, dir, branch string) {
	t.Helper()
	cur := strings.TrimSpace(gitRun(t, dir, "symbolic-ref", "--short", "HEAD"))
	gitRun(t, dir, "checkout", "-q", "-B", branch)
	require.NoError(t, os.WriteFile(filepath.Join(dir, strings.ReplaceAll(branch, "/", "-")+".txt"), []byte(branch), 0o644))
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "on "+branch)
	gitRun(t, dir, "checkout", "-q", cur)
}

// A local branch wins over a differing origin/<branch>, and nothing is
// fetched; a branch known only as origin/<branch> still seeds the run.
func TestPinBaseSeed_LocalBranchBeforeOriginTrackingRef(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, dir string)
		base  string
		want  string // ref whose tip seeds the run
	}{
		{"local wins over a differing origin branch", func(t *testing.T, dir string) {
			branchWithCommit(t, dir, "elsewhere")
			gitRun(t, dir, "update-ref", "refs/remotes/origin/feature/a", "elsewhere")
			branchWithCommit(t, dir, "feature/a")
			// An origin that cannot be fetched from: a fetch would fail the run.
			gitRun(t, dir, "remote", "add", "origin", filepath.Join(dir, "no-such-origin"))
		}, "feature/a", "feature/a"},
		{"origin tracking ref only", func(t *testing.T, dir string) {
			branchWithCommit(t, dir, "feature/b")
			gitRun(t, dir, "update-ref", "refs/remotes/origin/feature/b", "feature/b")
			gitRun(t, dir, "branch", "-q", "-D", "feature/b")
		}, "feature/b", "refs/remotes/origin/feature/b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			initGitRepo(t, dir)
			tc.setup(t, dir)
			d := &DaemonExecutor{projectDir: dir, baseBranch: tc.base, containerSeed: captureRepoSeed(dir)}

			require.NoError(t, d.pinBaseSeed(context.Background()))

			assert.Equal(t, strings.TrimSpace(gitRun(t, dir, "rev-parse", tc.want)), d.containerSeed.SHA)
			assert.NotEqual(t, gitHEAD(dir), d.containerSeed.SHA)
		})
	}
}

// With --repos api --base b, the selected repository and the one it depends on
// start from b; the project root, which the run does not select, keeps HEAD.
func TestPinBaseSeed_OnlySelectedRepositoriesStartFromTheBase(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("api/\nweb/\n.cloche/\n"), 0o644))
	gitRun(t, dir, "add", ".gitignore")
	gitRun(t, dir, "commit", "-q", "-m", "ignore nested repos")
	writeRepoConfig(t, dir, "[[repositories]]\nname = \"api\"\npath = \"api\"\ndepends_on = [\"web\"]\n\n[[repositories]]\nname = \"web\"\npath = \"web\"\n")
	for _, repo := range []string{"api", "web"} {
		initGitRepo(t, filepath.Join(dir, repo))
	}
	for _, repo := range []string{dir, filepath.Join(dir, "api"), filepath.Join(dir, "web")} {
		branchWithCommit(t, repo, "feature/a")
	}
	children, err := childRepoSeeds(dir)
	require.NoError(t, err)
	head := captureRepoSeed(dir)
	d := NewDaemonExecutor(DaemonExecutorConfig{
		ProjectDir: dir, AttemptID: "at01", BaseBranch: "feature/a",
		Store:         newAttemptStore(&domain.Attempt{ID: "at01", Repos: []string{"api"}}),
		ContainerSeed: head, ContainerSeedChildren: children,
	})

	require.NoError(t, d.pinBaseSeed(context.Background()))
	sel, err := d.attemptRepoSelection(context.Background())
	require.NoError(t, err)
	seed := d.pushSeedFor(nil, sel)

	for _, repo := range []string{"api", "web"} {
		want := strings.TrimSpace(gitRun(t, filepath.Join(dir, repo), "rev-parse", "feature/a"))
		assert.Equal(t, want, seed.CommitFor(repo), repo)
	}
	assert.Equal(t, head.SHA, seed.CommitFor(""), "the project root keeps its HEAD")
}
