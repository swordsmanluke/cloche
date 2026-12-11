package logstream

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestStartCallLogs_KeepsEachCallsShare(t *testing.T) {
	out := t.TempDir()
	write := func(name, line string) {
		f, err := os.OpenFile(filepath.Join(out, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		require.NoError(t, err)
		defer f.Close()
		_, err = f.WriteString(line + "\n")
		require.NoError(t, err)
	}
	run := func(calls, line string) {
		done := StartCallLogs(out, map[string]string{domain.StepCallPathKey: calls}, "test")
		write("test.log", line)
		write("full.log", line)
		done()
	}
	read := func(path string) string {
		b, err := os.ReadFile(filepath.Join(out, path))
		require.NoError(t, err)
		return string(b)
	}

	run("", "own")
	run("first", "one")
	run("first:inner", "nested")
	run("second", "two")

	// The flat log, which steps and prompts read, is unchanged in kind.
	assert.Equal(t, "own\none\nnested\ntwo\n", read("test.log"))
	assert.Equal(t, "own\n", read("calls/.root/test.log"))
	assert.Equal(t, "one\n", read("calls/first/test.log"))
	assert.Equal(t, "nested\n", read("calls/first/inner/test.log"))
	assert.Equal(t, "two\n", read("calls/second/test.log"))
	// A call's full.log includes what it called.
	assert.Equal(t, "one\nnested\n", read("calls/first/full.log"))
}

func TestStartCallLogs_NoCallPathWritesNothing(t *testing.T) {
	out := t.TempDir()
	done := StartCallLogs(out, map[string]string{}, "test")
	require.NoError(t, os.WriteFile(filepath.Join(out, "test.log"), []byte("x"), 0o644))
	done()
	assert.NoDirExists(t, filepath.Join(out, domain.CallLogsDir))
}

// A step killed before it could report still has its output in the call's
// tree once the copied-out logs are finished.
func TestFinishPendingCallLogs(t *testing.T) {
	out := t.TempDir()
	path := filepath.Join(out, "llm-write.log")
	require.NoError(t, os.WriteFile(path, []byte("earlier call\n"), 0o644))
	StartCallLogs(out, map[string]string{domain.StepCallPathKey: "develop"}, "write") // never finished
	require.NoError(t, os.WriteFile(path, []byte("earlier call\npartial\n"), 0o644))

	require.NoError(t, FinishPendingCallLogs(out))

	b, err := os.ReadFile(filepath.Join(out, "calls", "develop", "llm-write.log"))
	require.NoError(t, err)
	assert.Equal(t, "partial\n", string(b))
	assert.NoFileExists(t, filepath.Join(out, "calls", "develop", ".pending-write"))
}
