package prompt_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/agents/prompt"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// argvRecorder writes a fake non-claude agent that appends its argv (one line
// per call) to a log, then emits the marker when emitOnFirst is set or when
// called with the given flag.
func argvRecorder(t *testing.T, dir, body string) (script, log string) {
	t.Helper()
	log = filepath.Join(dir, "argv.log")
	script = filepath.Join(dir, "fake-agent.sh")
	require.NoError(t, os.WriteFile(script, []byte(
		"#!/bin/sh\ncat > /dev/null\necho \"$*\" >> "+log+"\n"+body), 0755))
	return script, log
}

func argvLines(t *testing.T, log string) []string {
	data, err := os.ReadFile(log)
	require.NoError(t, err)
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func TestAdapter_ResumeConversation_UsesConfiguredSyntax(t *testing.T) {
	dir := t.TempDir()
	script, log := argvRecorder(t, dir, "echo CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n")

	adapter := &prompt.Adapter{Commands: []string{script}, ResumeConversation: true}
	step := &domain.Step{
		Name: "implement", Type: domain.StepTypeAgent, Results: []string{"success", "fail"},
		Config: map[string]string{"prompt": "x", "continue_args": "continue --last"},
	}
	sr, err := adapter.Execute(context.Background(), step, dir)
	require.NoError(t, err)
	assert.Equal(t, "success", sr.Result)

	lines := argvLines(t, log)
	require.Len(t, lines, 1)
	assert.True(t, strings.HasPrefix(lines[0], "continue --last"), lines[0])
	assert.NotContains(t, lines[0], "-c ")
}

func TestAdapter_RecoveryTurn_UsesConfiguredSyntax(t *testing.T) {
	dir := t.TempDir()
	script, log := argvRecorder(t, dir,
		"echo 'did real work'\nif [ \"$1\" = \"continue\" ]; then echo CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success; fi\n")

	adapter := &prompt.Adapter{Commands: []string{script}}
	step := &domain.Step{
		Name: "implement", Type: domain.StepTypeAgent, Results: []string{"success", "fail"},
		Config: map[string]string{"prompt": "x", "continue_args": "continue --last"},
	}
	sr, err := adapter.Execute(context.Background(), step, dir)
	require.NoError(t, err)
	assert.Equal(t, "success", sr.Result)

	lines := argvLines(t, log)
	require.Len(t, lines, 2)
	assert.True(t, strings.HasPrefix(lines[1], "continue --last"), lines[1])
}
