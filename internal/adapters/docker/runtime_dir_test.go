package docker

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The workspace-sync scripts run inside containers via `docker exec`; run
// them with the local sh to check what they do to a directory.
func runDirScript(t *testing.T, script, dir string) {
	t.Helper()
	out, err := exec.Command("sh", "-c", script, "sh", dir).CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestEmptyDirScript_RemovesContentsKeepsDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub", ".git"), 0o755))
	for _, f := range []string{"README.md", ".hidden", "..odd", "sub/x.go", "sub/.git/HEAD", "with space.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644))
	}
	outside := filepath.Join(filepath.Dir(dir), "keep.txt")
	require.NoError(t, os.WriteFile(outside, []byte("x"), 0o644))
	require.NoError(t, os.Symlink(filepath.Dir(dir), filepath.Join(dir, "up")))

	runDirScript(t, emptyDirScript, dir)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err, "the directory itself stays (it may be a mount point)")
	assert.Empty(t, entries, "dotfiles included")
	assert.FileExists(t, outside, "a symlink is removed, not followed")

	runDirScript(t, emptyDirScript, dir) // already empty: still succeeds
}

func TestMatchDirOwnerScript_Runs(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644))
	// Everything here is already ours; the script must still succeed.
	runDirScript(t, matchDirOwnerScript, dir)
}
