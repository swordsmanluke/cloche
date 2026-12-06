package grpc

import (
	"context"
	"os/exec"
	"testing"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
)

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return string(out)
}

func TestRollbackBranchesDeletesRefOnlyBranches(t *testing.T) {
	repo := t.TempDir()
	gitRun(t, repo, "init", "-q")
	gitRun(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	sha := gitRun(t, repo, "rev-parse", "HEAD")
	wt, err := docker.PrepareExtractBranch(context.Background(), docker.PrepareOptions{ProjectDir: repo, BaseSHA: sha[:len(sha)-1], Branch: "cloche/r1"})
	if err != nil {
		t.Fatal(err)
	}
	rollbackBranches(context.Background(), []repoWorktree{{Repo: resolvedRepo{Path: repo}, Worktree: wt}})
	if err := exec.Command("git", "-C", repo, "rev-parse", "--verify", "refs/heads/cloche/r1").Run(); err == nil {
		t.Error("branch should be deleted by rollback")
	}
}
