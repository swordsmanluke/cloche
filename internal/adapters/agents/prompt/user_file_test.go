package prompt

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveContent_FallsBackToUserDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := filepath.Join(t.TempDir(), "proj")
	user := filepath.Join(home, ".config", "cloche", "proj")
	require.NoError(t, os.MkdirAll(filepath.Join(project, ".cloche", "prompts"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(user, "prompts"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(project, ".cloche", "prompts", "both.md"), []byte("project"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(user, "prompts", "both.md"), []byte("user"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(user, "prompts", "only.md"), []byte("user-only"), 0o644))

	got, err := resolveContent(`file(".cloche/prompts/only.md")`, project)
	require.NoError(t, err)
	assert.Equal(t, "user-only", got)
	got, err = resolveContent(`file(".cloche/prompts/both.md")`, project)
	require.NoError(t, err)
	assert.Equal(t, "project", got)
	_, err = resolveContent(`file(".cloche/prompts/none.md")`, project)
	assert.Error(t, err)
}
