package docker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestExtractResults_ShallowCloneCommit checks that a commit made inside a
// --depth 1 container clone extracts onto the host branch on top of the base
// commit: extraction reads the container's tree, never its history.
func TestExtractResults_ShallowCloneCommit(t *testing.T) {
	repoDir, baseSHA := setupTestRepo(t)
	gitIn(t, repoDir, "config", "commit.gpgsign", "false")
	// A later host commit, so the base is not the source's tip.
	writeFile(t, filepath.Join(repoDir, "later.txt"), "x")
	gitIn(t, repoDir, "add", ".")
	gitIn(t, repoDir, "commit", "-q", "-m", "later host commit")

	// The container's workspace: a depth-1 clone at the base commit.
	ws := filepath.Join(t.TempDir(), "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, ws, "init", "--quiet", ".")
	gitIn(t, ws, "fetch", "--quiet", "--depth", "1", "file://"+repoDir, baseSHA)
	gitIn(t, ws, "checkout", "--quiet", "--detach", baseSHA)
	if gitIn(t, ws, "rev-parse", "--is-shallow-repository") != "true" {
		t.Fatal("fixture clone is not shallow")
	}
	writeFile(t, filepath.Join(ws, "feature.txt"), "agent work\n")
	gitIn(t, ws, "add", ".")
	gitIn(t, ws, "commit", "-q", "-m", "agent: add feature")

	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(LocalDockerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_WS", ws)
	stubOverridesManifest(t, nil)

	branch := "cloche/shallow-run"
	if _, err := PrepareExtractBranch(context.Background(), PrepareOptions{ProjectDir: repoDir, BaseSHA: baseSHA, Branch: branch}); err != nil {
		t.Fatal(err)
	}
	res, err := ExtractResults(context.Background(), ExtractOptions{
		ContainerID: "fake", RepoDir: repoDir, Branch: branch, BaseSHA: baseSHA, RunID: "shallow-run",
		WorkflowName: "develop", Result: "succeeded", ScopedDir: filepath.Join(t.TempDir(), "repo.git"),
	})
	if err != nil {
		t.Fatalf("ExtractResults: %v", err)
	}
	if got := gitIn(t, repoDir, "rev-parse", res.Branch+"^"); got != baseSHA {
		t.Errorf("extracted commit parent = %s, want base %s", got, baseSHA)
	}
	if got := gitIn(t, repoDir, "show", res.Branch+":feature.txt"); got != "agent work" {
		t.Errorf("feature.txt = %q", got)
	}
	if msg := gitIn(t, repoDir, "log", "-1", "--format=%B", res.Branch); !strings.Contains(msg, "agent: add feature") {
		t.Errorf("agent commit subject missing from extracted message: %q", msg)
	}
}
