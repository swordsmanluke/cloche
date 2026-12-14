package docker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// widenFixture is a monorepo whose base is delivered to a "container" as a
// filtered pack for billing alone, and a result commit that fixes ledger.
func widenFixture(t *testing.T) (repo, base, result, root string, tr *fakeExecTransport) {
	t.Helper()
	repo = t.TempDir()
	git(t, repo, "init", "-q", "-b", "master")
	put := func(f, content string) {
		full := filepath.Join(repo, f)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
	}
	for _, f := range []string{"go.mod", "services/billing/b.go", "services/ledger/l.go", "services/ledger/old.go", "docs/a.md"} {
		put(f, "base "+f+"\n")
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "base")
	base = git(t, repo, "rev-parse", "HEAD")

	// The child's result: a fix, a new file and a deletion in ledger, and an
	// executable script.
	put("services/ledger/l.go", "fixed\n")
	put("services/ledger/new.go", "new\n")
	put("services/ledger/run.sh", "#!/bin/sh\n")
	require.NoError(t, os.Chmod(filepath.Join(repo, "services/ledger/run.sh"), 0o755))
	require.NoError(t, os.Remove(filepath.Join(repo, "services/ledger/old.go")))
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "result")
	result = git(t, repo, "rev-parse", "HEAD")
	git(t, repo, "reset", "-q", "--hard", base)

	root = filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, os.MkdirAll(root, 0o755))
	tr = &fakeExecTransport{root: root}
	filter := SeedFilter(ports.ContainerConfig{SubsetScopes: map[string][]string{"": {"services/billing", "go.mod"}}})
	require.NoError(t, SeedWorkspace(context.Background(), tr, ports.PushSeed{RepoDir: repo, BaseSHA: base, Branch: "master"}, filter))
	return repo, base, result, root, tr
}

// The parent is a partial clone: widening it for ledger sends the unit's base
// first, so git status shows exactly the child's fixes.
func TestWidenWorkspace_StatusShowsExactlyTheChildsFixes(t *testing.T) {
	repo, base, result, root, tr := widenFixture(t)
	require.NoFileExists(t, filepath.Join(root, "services/ledger/l.go"))
	// Without the unit's blobs git cannot even compare the tree.
	blob := git(t, repo, "rev-parse", base+":services/ledger/old.go")
	require.Error(t, exec.Command("git", "-C", root, "cat-file", "-e", blob).Run())

	require.NoError(t, WidenWorkspace(context.Background(), tr, WidenOptions{
		RepoDir: repo, BaseSHA: base, Result: result,
		Units: []string{"services/ledger"}, Deleted: []string{"services/ledger/old.go"},
	}))

	status := git(t, root, "status", "--porcelain")
	assert.Equal(t, sortLines("D services/ledger/old.go\n M services/ledger/l.go\n?? services/ledger/new.go\n?? services/ledger/run.sh"), sortLines(status))
	assert.Equal(t, "fixed\n", mustRead(t, filepath.Join(root, "services/ledger/l.go")))
	info, err := os.Stat(filepath.Join(root, "services/ledger/run.sh"))
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&0o100, "the script stays executable")
	assert.NoFileExists(t, filepath.Join(root, "docs/a.md"), "nothing but the unit is added")
	assert.Equal(t, base, git(t, root, "rev-parse", "HEAD"))
	// The parent's own cone still holds billing.
	assert.FileExists(t, filepath.Join(root, "services/billing/b.go"))
}

func TestWidenWorkspace_FailureNamesTheStep(t *testing.T) {
	repo, base, result, _, tr := widenFixture(t)
	err := WidenWorkspace(context.Background(), tr, WidenOptions{
		RepoDir: repo, BaseSHA: base, Result: result, Units: []string{"services/ledger"}, Sub: "missing/sub",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "widening")
}

// A root-level file is held by every cone checkout: it needs a copy, not a
// pack or a sparse change.
func TestWidenWorkspace_RootFileUnitIsOnlyCopied(t *testing.T) {
	repo, base, _, root, tr := widenFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "go.mod"), []byte("changed\n"), 0o644))
	git(t, repo, "commit", "-q", "-am", "mod")
	result := git(t, repo, "rev-parse", "HEAD")
	git(t, repo, "reset", "-q", "--hard", base)

	before := len(tr.calls)
	require.NoError(t, WidenWorkspace(context.Background(), tr, WidenOptions{
		RepoDir: repo, BaseSHA: base, Result: result, Units: []string{"go.mod"},
	}))
	assert.Equal(t, "M go.mod", git(t, root, "status", "--porcelain"))
	for _, c := range tr.calls[before:] {
		assert.NotContains(t, c, "sparse-checkout", "no sparse change for a root file")
	}
}

func sortLines(s string) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}
