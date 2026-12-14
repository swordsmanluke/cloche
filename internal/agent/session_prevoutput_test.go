package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/agents/prompt"
)

func TestLoadPrevOutput(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "test.log"), []byte("FAIL: x\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "think.log"),
		[]byte(`{"type":"result","subtype":"success","result":"done"}`+"\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "..log"), []byte("secret"), 0o644))

	assert.Equal(t, "FAIL: x\n", loadPrevOutput(dir, "test", prompt.PrevKindScript, 1000))
	assert.Equal(t, "done", loadPrevOutput(dir, "think", prompt.PrevKindAgent, 1000))
	assert.Equal(t, "", loadPrevOutput(dir, "", prompt.PrevKindScript, 1000))
	assert.Equal(t, "", loadPrevOutput(dir, "missing", prompt.PrevKindScript, 1000))
	assert.Equal(t, "", loadPrevOutput(dir, "..", prompt.PrevKindScript, 1000))
	assert.Equal(t, "", loadPrevOutput(filepath.Join(dir, "sub"), "../test", prompt.PrevKindScript, 1000))
	assert.Equal(t, "", loadPrevOutput(dir, `a\b`, prompt.PrevKindScript, 1000))
}
