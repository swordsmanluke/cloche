package host

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBaseBranchFromLabels(t *testing.T) {
	for _, tc := range []struct {
		labels []string
		want   string
	}{
		{nil, ""},
		{[]string{"ready", "database:x"}, ""},
		{[]string{"ready", "base:release/1.x"}, "release/1.x"},
	} {
		got, err := BaseBranchFromLabels(tc.labels)
		require.NoError(t, err, tc.labels)
		assert.Equal(t, tc.want, got, tc.labels)
	}

	for _, labels := range [][]string{
		{"base:"}, {"base:-x"}, {"base:HEAD"}, {"base:a..b"}, {"base:a b"},
		{"base:main~1"}, {"base:@{-1}"}, {"base:x.lock"}, {"base:a", "base:b"},
	} {
		_, err := BaseBranchFromLabels(labels)
		assert.Error(t, err, labels)
	}
}

func TestResolveBaseBranch(t *testing.T) {
	for _, tc := range []struct {
		field  string
		labels []string
		want   string
	}{
		{"", nil, ""},
		{"", []string{"base:a"}, "a"},
		{"a", []string{"ready"}, "a"},
		{"a", []string{"base:a"}, "a"},
	} {
		got, err := ResolveBaseBranch(tc.field, tc.labels)
		require.NoError(t, err, tc)
		assert.Equal(t, tc.want, got, tc)
	}

	for _, tc := range []struct {
		field  string
		labels []string
	}{
		{"-x", nil},
		{"HEAD", nil},
		{" a", nil},
		{"a", []string{"base:b"}},
		{"a", []string{"base:"}},
		{"a", []string{"base:a", "base:b"}},
	} {
		_, err := ResolveBaseBranch(tc.field, tc.labels)
		assert.Error(t, err, tc)
	}
}

func baseTestRepo(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
}

func TestCheckBaseBranch_OnlyBranchesCount(t *testing.T) {
	dir := t.TempDir()
	baseTestRepo(t, dir)
	require.NoError(t, exec.Command("git", "-C", dir, "tag", "v1").Run())

	assert.ErrorContains(t, CheckBaseBranch(dir, "v1", nil), "does not exist")
}

// A configured repo that was never cloned must not be answered by the
// enclosing project repository, which has the branch.
func TestCheckBaseBranch_UnclonedNestedRepo(t *testing.T) {
	dir := t.TempDir()
	baseTestRepo(t, dir)
	require.NoError(t, exec.Command("git", "-C", dir, "branch", "release").Run())
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "api"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "config.toml"),
		[]byte("[[repositories]]\nname = \"api\"\npath = \"api\"\n"), 0o644))

	assert.ErrorContains(t, CheckBaseBranch(dir, "release", nil), `repository "api"`)
}

// A branch that exists only as origin/<branch> is accepted.
func TestCheckBaseBranch_OriginOnlyBranch(t *testing.T) {
	dir := t.TempDir()
	baseTestRepo(t, dir)
	require.NoError(t, exec.Command("git", "-C", dir, "update-ref", "refs/remotes/origin/release/2.x", "HEAD").Run())

	assert.NoError(t, CheckBaseBranch(dir, "release/2.x", nil))
}

// The branch must exist in every repository the task selects, and only those
// are checked.
func TestCheckBaseBranch_EverySelectedRepository(t *testing.T) {
	dir := t.TempDir()
	baseTestRepo(t, dir)
	for _, name := range []string{"api", "web"} {
		baseTestRepo(t, filepath.Join(dir, name))
	}
	require.NoError(t, exec.Command("git", "-C", filepath.Join(dir, "api"), "branch", "release/1.x").Run())
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "config.toml"),
		[]byte("[[repositories]]\nname = \"api\"\npath = \"api\"\n\n[[repositories]]\nname = \"web\"\npath = \"web\"\n"), 0o644))

	err := CheckBaseBranch(dir, "release/1.x", []string{"api", "web"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "release/1.x")
	assert.Contains(t, err.Error(), `repository "web"`)

	assert.NoError(t, CheckBaseBranch(dir, "release/1.x", []string{"api"}))
}
