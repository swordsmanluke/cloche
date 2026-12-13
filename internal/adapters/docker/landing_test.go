package docker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// A symlink that validateTree puts back is still named when it is outside the
// set, and a sibling sharing a prefix with a landable path is outside it.
func TestExtractFetchLandingNamesRefusedAndPrefixSiblings(t *testing.T) {
	repo, base, ws, opts := fetchExtractFixture(t)
	require.NoError(t, os.MkdirAll(filepath.Join(ws, "app"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(ws, "app-v2"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(ws, ".cloche"), 0o755))
	writeFile(t, filepath.Join(ws, "app/in.txt"), "in\n")
	writeFile(t, filepath.Join(ws, ".cloche/notes.md"), "root-subset files land\n")
	writeFile(t, filepath.Join(ws, "app-v2/out.txt"), "out\n")
	require.NoError(t, os.Symlink("/etc/passwd", filepath.Join(ws, "leak")))
	opts.LandablePaths = []string{"app"}

	_, err := ExtractResults(context.Background(), opts)

	var outside *OutsideLandableError
	require.True(t, errors.As(err, &outside), "error = %v", err)
	assert.Equal(t, []string{"app-v2/out.txt", "leak"}, outside.Paths)
	assert.Equal(t, base, gitIn(t, repo, "rev-parse", opts.Branch), "nothing is published")
}

// Edits to a selected component, to its depends_on component and to a shared
// path all land, and the result branch changes those files and nothing else.
func TestExtractLandsDependencyAndSharedPaths(t *testing.T) {
	repo, base, ws, opts := fetchExtractFixture(t)
	writeFile(t, filepath.Join(ws, "services/billing/billing.go"), "billing\n")
	writeFile(t, filepath.Join(ws, "libs/money/money.go"), "money\n")
	writeFile(t, filepath.Join(ws, "keep.txt"), "shared edit\n")
	opts.LandablePaths = []string{"services/billing", "libs/money", "keep.txt"}

	_, err := ExtractResults(context.Background(), opts)

	require.NoError(t, err)
	changed := strings.Fields(gitIn(t, repo, "diff", "--name-only", base, opts.Branch))
	assert.ElementsMatch(t, []string{"services/billing/billing.go", "libs/money/money.go", "keep.txt"}, changed)
}

// Two subset runs from one base, each editing its own component, publish
// branches that merge without conflict into main.
func TestExtractDisjointSubsetRunsMergeBackToBack(t *testing.T) {
	repo, _, ws1, opts1 := fetchExtractFixture(t)
	writeFile(t, filepath.Join(ws1, "services/billing/billing.go"), "billing\n")
	opts1.LandablePaths = []string{"services/billing"}
	_, err := ExtractResults(context.Background(), opts1)
	require.NoError(t, err)

	ws2 := fakeContainer(t, repo)
	opts2 := opts1
	opts2.Branch = "cloche/c-d"
	opts2.ScopedDir = filepath.Join(t.TempDir(), "git", "repo.git")
	opts2.LandablePaths = []string{"services/ledger"}
	_, err = PrepareExtractBranch(context.Background(), PrepareOptions{ProjectDir: repo, BaseSHA: opts2.BaseSHA, Branch: opts2.Branch})
	require.NoError(t, err)
	writeFile(t, filepath.Join(ws2, "services/ledger/ledger.go"), "ledger\n")
	_, err = ExtractResults(context.Background(), opts2)
	require.NoError(t, err)

	gitIn(t, repo, "merge", "-q", "--no-edit", opts1.Branch)
	gitIn(t, repo, "merge", "-q", "--no-edit", opts2.Branch)
	assert.Equal(t, "billing", gitIn(t, repo, "show", "HEAD:services/billing/billing.go"))
	assert.Equal(t, "ledger", gitIn(t, repo, "show", "HEAD:services/ledger/ledger.go"))
}

// A run limited to a component's paths that edits a tracked root file fails,
// naming the file; nothing is published.
func TestExtractFetchLandingRefusesAnEditedRootFile(t *testing.T) {
	repo, base, ws, opts := fetchExtractFixture(t)
	writeFile(t, filepath.Join(ws, "keep.txt"), "edited by the run\n")
	opts.LandablePaths = []string{"app"}

	_, err := ExtractResults(context.Background(), opts)

	var outside *OutsideLandableError
	require.True(t, errors.As(err, &outside), "error = %v", err)
	assert.Equal(t, []string{"keep.txt"}, outside.Paths)
	assert.Contains(t, err.Error(), "keep.txt")
	assert.Equal(t, base, gitIn(t, repo, "rev-parse", opts.Branch), "nothing is published")
}

// A run holding only a component's paths, seeded at the tip an earlier step
// published, lands its fix on top of that tip: what the earlier step changed
// outside the subset (modified, added, deleted) is kept.
func TestExtract_EarlierChangesOutsideTheSubsetSurvive(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	git(t, repo, "init", "-q", "-b", "master")
	put := func(rel, content string) {
		writeFile(t, filepath.Join(repo, rel), content)
	}
	for _, f := range []string{"go.mod", "services/billing/b.go", "libs/money/m.go", "services/ledger/l.go", "services/ledger/old.go"} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(repo, f)), 0o755))
		put(f, "base "+f+"\n")
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "base")

	// The earlier step's published result.
	put("services/ledger/l.go", "develop l.go\n")
	put("services/ledger/new.go", "develop new.go\n")
	require.NoError(t, os.Remove(filepath.Join(repo, "services/ledger/old.go")))
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "develop")
	tip := git(t, repo, "rev-parse", "HEAD")

	landable := []string{"services/billing", "libs/money", "go.mod"}
	ws := filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, os.MkdirAll(ws, 0o755))
	filter := SeedFilter(ports.ContainerConfig{SubsetScopes: map[string][]string{"": landable}})
	require.NoError(t, SeedWorkspace(ctx, &fakeExecTransport{root: ws}, ports.PushSeed{RepoDir: repo, BaseSHA: tip, Branch: "master"}, filter))
	require.NoFileExists(t, filepath.Join(ws, "services/ledger/l.go"), "the ledger is outside the container's subset")

	writeFile(t, filepath.Join(ws, "services/billing/b.go"), "check fix\n")
	wt, err := PrepareExtractBranch(ctx, PrepareOptions{ProjectDir: repo, BaseSHA: tip, Branch: "cloche/a-b"})
	require.NoError(t, err)
	_, err = ExtractFromLocalWorkspace(ctx, ExtractOptions{
		ContainerID: "c1", RepoDir: repo, Branch: wt.Branch, BaseSHA: tip, RunID: "r1", WorkflowName: "check",
		Result: "succeeded", LandablePaths: landable, ScopedDir: filepath.Join(t.TempDir(), "git", "repo.git"),
	}, ws)
	require.NoError(t, err)

	show := func(rel string) string { return git(t, repo, "show", wt.Branch+":"+rel) }
	assert.Equal(t, "check fix", show("services/billing/b.go"))
	assert.Equal(t, "develop l.go", show("services/ledger/l.go"))
	assert.Equal(t, "develop new.go", show("services/ledger/new.go"))
	assert.Error(t, exec.Command("git", "-C", repo, "cat-file", "-e", wt.Branch+":services/ledger/old.go").Run(), "develop's deletion is kept")
}
