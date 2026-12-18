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

// kvStore is a fake KV usable as both reader and writer.
type kvStore struct{ data map[string]string }

func (k *kvStore) Set(_ context.Context, key, v string) error { k.data[key] = v; return nil }
func (k *kvStore) Get(_ context.Context, key string) (string, bool, error) {
	v, ok := k.data[key]
	return v, ok, nil
}

const oscReport = "printf '\\033]7577;fake-agent.sh --resume abc\\007'\n"

func TestAdapter_CapturesAndUsesDiscoveredResumeCommand(t *testing.T) {
	dir := t.TempDir()
	script, log := argvRecorder(t, dir, oscReport+"echo CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n")
	kv := &kvStore{data: map[string]string{}}
	step := &domain.Step{
		Name: "implement", Type: domain.StepTypeAgent, Results: []string{"success", "fail"},
		Config: map[string]string{"prompt": "x"},
	}

	// non-streaming path: capture
	adapter := &prompt.Adapter{Commands: []string{script}, KV: kv, KVWriter: kv}
	_, err := adapter.Execute(context.Background(), step, dir)
	require.NoError(t, err)
	assert.Equal(t, "fake-agent.sh --resume abc", kv.data["_help.agent_resume_cmd.fake-agent.sh"])

	// retry uses discovered args
	retry := &prompt.Adapter{Commands: []string{script}, KV: kv, KVWriter: kv, ResumeConversation: true}
	_, err = retry.Execute(context.Background(), step, dir)
	require.NoError(t, err)
	lines := argvLines(t, log)
	assert.True(t, strings.HasPrefix(lines[len(lines)-1], "--resume abc"), lines)
}

func TestAdapter_RecoveryTurn_CapturesAndUsesDiscovered(t *testing.T) {
	dir := t.TempDir()
	script, log := argvRecorder(t, dir,
		oscReport+"echo 'did work'\nif [ \"$1\" = \"--resume\" ]; then echo CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success; fi\n")
	kv := &kvStore{data: map[string]string{}}
	adapter := &prompt.Adapter{Commands: []string{script}, KV: kv, KVWriter: kv}
	step := &domain.Step{
		Name: "implement", Type: domain.StepTypeAgent, Results: []string{"success", "fail"},
		Config: map[string]string{"prompt": "x"},
	}
	sr, err := adapter.Execute(context.Background(), step, dir)
	require.NoError(t, err)
	assert.Equal(t, "success", sr.Result)
	lines := argvLines(t, log)
	require.Len(t, lines, 2)
	assert.True(t, strings.HasPrefix(lines[1], "--resume abc"), lines[1])
	assert.Equal(t, "fake-agent.sh --resume abc", kv.data["_help.agent_resume_cmd.fake-agent.sh"])
}

func TestAdapter_NoResumeReport_NoKVWrite(t *testing.T) {
	dir := t.TempDir()
	script, _ := argvRecorder(t, dir, "echo CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n")
	kv := &kvStore{data: map[string]string{}}
	adapter := &prompt.Adapter{Commands: []string{script}, KV: kv, KVWriter: kv}
	step := &domain.Step{
		Name: "implement", Type: domain.StepTypeAgent, Results: []string{"success", "fail"},
		Config: map[string]string{"prompt": "x"},
	}
	_, err := adapter.Execute(context.Background(), step, dir)
	require.NoError(t, err)
	assert.Empty(t, kv.data)
}
