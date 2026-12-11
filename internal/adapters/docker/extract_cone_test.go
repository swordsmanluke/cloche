package docker

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The throwaway-git-dir fallback must keep a sibling of a cone directory: git
// itself writes the shared parent as "/services/" + "!/services/*/".
func TestExtractFetchFallbackKeepsSiblingsInAGitWrittenCone(t *testing.T) {
	repo, _ := setupTestRepo(t)
	gitIn(t, repo, "config", "commit.gpgsign", "false")
	for _, f := range []string{"services/billing/b.go", "services/ledger/l.go"} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(repo, f)), 0o755))
		writeFile(t, filepath.Join(repo, f), "base\n")
	}
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", "services")
	base := gitIn(t, repo, "rev-parse", "HEAD")
	ws := fakeContainer(t, repo)
	gitIn(t, ws, "sparse-checkout", "set", "--cone", "services/billing")
	writeFile(t, filepath.Join(ws, "services/billing/b.go"), "edited\n")
	writeFile(t, filepath.Join(ws, ".git", "HEAD"), "garbage\n") // forces the fallback

	wt, err := PrepareExtractBranch(context.Background(), PrepareOptions{ProjectDir: repo, BaseSHA: base, Branch: "cloche/cone"})
	require.NoError(t, err)
	_, err = ExtractResults(context.Background(), ExtractOptions{
		ContainerID: "c1", RepoDir: repo, Branch: wt.Branch, BaseSHA: base, RunID: "r1",
		ScopedDir: filepath.Join(t.TempDir(), "repo.git"),
	})
	require.NoError(t, err)
	assert.Equal(t, "services/billing/b.go", gitIn(t, repo, "diff", "--name-status", "--no-renames", base, wt.Branch)[2:])
}
