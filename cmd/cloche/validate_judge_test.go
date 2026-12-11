package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeClocheFile(t *testing.T, dir, name, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", name), []byte(content), 0o644))
}

func TestValidateQuestionsJudgeConfigWarning(t *testing.T) {
	t.Run("judge = false points at SAGA_JUDGE", func(t *testing.T) {
		dir := t.TempDir()
		writeClocheFile(t, dir, "config.toml", "[questions]\njudge = false\n")
		w := validateProjectWarnings(dir, "")
		require.Len(t, w, 1)
		assert.Contains(t, w[0], `env.SAGA_JUDGE = "off"`)
	})
	t.Run("silent without the setting", func(t *testing.T) {
		dir := t.TempDir()
		writeClocheFile(t, dir, "config.toml", "[questions]\n")
		assert.Empty(t, validateQuestionsConfigWarnings(dir))
	})
}

func TestValidateProjectJudgeWorkflowWarning(t *testing.T) {
	dir := t.TempDir()
	writeClocheFile(t, dir, "judge.cloche", "workflow judge {\n  step run {\n    run = \"true\"\n    results = [success]\n  }\n  run:success -> done\n}\n")
	workflows, errs := parseAllWorkflowFiles(filepath.Join(dir, ".cloche"))
	require.Empty(t, errs)
	w := validateJudgeWorkflowWarnings(workflows)
	require.Len(t, w, 1)
	assert.Contains(t, w[0], "move its prompt into the question module")
	assert.Contains(t, w[0], "judge.cloche")
	assert.Empty(t, validateJudgeWorkflowWarnings(nil))
}
