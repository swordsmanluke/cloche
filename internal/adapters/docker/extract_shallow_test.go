package docker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestExtractResults_ShallowCloneCommit checks that a commit made inside a
// --depth 1 container clone extracts onto the host branch on top of the base
// commit: extraction reads the container's tree (and its base..HEAD log, which
// a shallow root still answers), never its history.
func TestExtractResults_ShallowCloneCommit(t *testing.T) {
	repoDir, baseSHA := setupTestRepo(t)
	gitEnv := append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test.com")
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = gitEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	// A later host commit, so the base is not the source's tip.
	if err := os.WriteFile(filepath.Join(repoDir, "later.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(repoDir, "add", ".")
	git(repoDir, "commit", "-m", "later host commit")

	// The container's workspace: a depth-1 clone at the base commit.
	ws := t.TempDir()
	git(ws, "init", "--quiet", ".")
	git(ws, "fetch", "--quiet", "--depth", "1", "file://"+repoDir, baseSHA)
	git(ws, "checkout", "--quiet", "--detach", baseSHA)
	if git(ws, "rev-parse", "--is-shallow-repository") != "true" {
		t.Fatal("fixture clone is not shallow")
	}
	if err := os.WriteFile(filepath.Join(ws, "feature.txt"), []byte("agent work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(ws, "add", ".")
	git(ws, "commit", "-m", "agent: add feature")

	overrideDockerCp(t, ws)
	orig := dockerExec
	dockerExec = func(ctx context.Context, _ string, cmd ...string) ([]byte, error) {
		for i, a := range cmd {
			if a == "-C" && i+1 < len(cmd) {
				cmd[i+1] = ws
			}
		}
		c := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
		c.Env = gitEnv
		return c.Output()
	}
	t.Cleanup(func() { dockerExec = orig })

	runID := "shallow-run"
	wt := prepareForTest(t, repoDir, baseSHA, runID)
	res, err := ExtractResults(context.Background(), ExtractOptions{
		ContainerID: "fake", WorktreeDir: wt.Dir, Branch: wt.Branch,
		BaseSHA: baseSHA, RunID: runID, WorkflowName: "develop", Result: "succeeded",
	})
	if err != nil {
		t.Fatalf("ExtractResults: %v", err)
	}
	if got := git(repoDir, "rev-parse", res.Branch+"^"); got != baseSHA {
		t.Errorf("extracted commit parent = %s, want base %s", got, baseSHA)
	}
	if got := git(repoDir, "show", res.Branch+":feature.txt"); got != "agent work" {
		t.Errorf("feature.txt = %q", got)
	}
	if msg := git(repoDir, "log", "-1", "--format=%B", res.Branch); !strings.Contains(msg, "agent: add feature") {
		t.Errorf("agent commit subject missing from extracted message: %q", msg)
	}
}
