package grpc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A depends_on repository follows the run's base like a selected one, and a
// missing base branch in it fails the run (CLOCHE-A328). Unselected
// repositories are left alone.
func TestApplyRunBase_DependenciesFollowTheBase(t *testing.T) {
	project := t.TempDir()
	initGitRepo(t, project)
	require.NoError(t, os.MkdirAll(filepath.Join(project, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(project, ".cloche", "config.toml"), []byte(`
[[repositories]]
name = "a"
path = "./a"
depends_on = ["b"]
[[repositories]]
name = "b"
path = "./b"
[[repositories]]
name = "c"
path = "./c"
`), 0o644))
	tips := map[string]map[string]string{}
	for _, r := range []string{"a", "b", "c"} {
		dir := filepath.Join(project, r)
		initGitRepo(t, dir)
		tips[r] = map[string]string{}
		for _, b := range []string{"main", "rel", "feat"} {
			gitRun(t, dir, "checkout", "-q", "-B", b)
			gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", b)
			tips[r][b] = gitHEAD(dir)
		}
	}
	children, err := childRepoSeeds(project)
	require.NoError(t, err)
	root := captureRepoSeed(project)
	seedOf := func(cs []ChildRepoSeed, name string) RepoSeed {
		for _, c := range cs {
			if c.Name == name {
				return c.Seed
			}
		}
		return RepoSeed{}
	}

	_, got, err := applyRunBase(project, "", []string{"a"}, root, children)
	require.NoError(t, err)
	assert.Equal(t, RepoSeed{SHA: tips["b"]["main"], Branch: "main"}, seedOf(got, "b"))
	assert.Equal(t, RepoSeed{SHA: tips["c"]["feat"], Branch: "feat"}, seedOf(got, "c"))

	_, got, err = applyRunBase(project, "rel", []string{"a"}, root, children)
	require.NoError(t, err)
	assert.Equal(t, RepoSeed{SHA: tips["a"]["rel"], Branch: "rel"}, seedOf(got, "a"))
	assert.Equal(t, RepoSeed{SHA: tips["b"]["rel"], Branch: "rel"}, seedOf(got, "b"))

	gitRun(t, filepath.Join(project, "b"), "branch", "-q", "-D", "rel")
	_, _, err = applyRunBase(project, "rel", []string{"a"}, root, children)
	assert.ErrorContains(t, err, `repository "b"`)
}
