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

func TestLoadFirstPrevOutput(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name+".log"), []byte(text), 0o644))
	}
	c := func(names ...string) []prompt.PrevCandidate {
		var out []prompt.PrevCandidate
		for _, n := range names {
			out = append(out, prompt.PrevCandidate{Name: n, Kind: prompt.PrevKindScript})
		}
		return out
	}

	// only the second wire source has a log
	write("b", "from b\n")
	assert.Equal(t, "from b\n", loadFirstPrevOutput(dir, c("a", "b"), 1000))

	// a missing prompt_step falls back to the wire; the present one wins otherwise
	assert.Equal(t, "from b\n", loadFirstPrevOutput(dir, c("ps", "b"), 1000))
	write("ps", "from ps\n")
	assert.Equal(t, "from ps\n", loadFirstPrevOutput(dir, c("ps", "b"), 1000))

	// none, or only unsafe names
	assert.Equal(t, "", loadFirstPrevOutput(dir, c("x", "y"), 1000))
	assert.Equal(t, "", loadFirstPrevOutput(dir, nil, 1000))
	assert.Equal(t, "", loadFirstPrevOutput(filepath.Join(dir, "sub"), c("..", "a/b", "../b"), 1000))

	// each candidate is condensed with its own kind
	write("think", `{"type":"result","subtype":"success","result":"done"}`+"\n")
	got := loadFirstPrevOutput(dir, []prompt.PrevCandidate{{Name: "nolog"}, {Name: "think", Kind: prompt.PrevKindAgent}}, 1000)
	assert.Equal(t, "done", got)
}
