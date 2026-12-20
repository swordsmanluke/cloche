package config

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadDaemonConfig(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
[daemon]
listen = "localhost:9090"
http = "localhost:8080"
image = "my-agent:v2"
db = "/var/lib/cloche/data.db"
runtime = "local"
agent_path = "/usr/local/bin/cloche-agent"
llm_command = "claude"
`), 0644)

	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, "localhost:9090", cfg.Daemon.Listen)
	assert.Equal(t, "localhost:8080", cfg.Daemon.HTTP)
	assert.Equal(t, "my-agent:v2", cfg.Daemon.Image)
	assert.Equal(t, "/var/lib/cloche/data.db", cfg.Daemon.DB)
	assert.Equal(t, "local", cfg.Daemon.Runtime)
	assert.Equal(t, "/usr/local/bin/cloche-agent", cfg.Daemon.AgentPath)
	assert.Equal(t, "claude", cfg.Daemon.LLMCommand)
}

func TestLoadDaemonConfigDefaults(t *testing.T) {
	dir := t.TempDir()

	cfg, err := Load(dir)
	require.NoError(t, err)
	// All daemon fields default to zero values (empty strings)
	assert.Equal(t, "", cfg.Daemon.Listen)
	assert.Equal(t, "", cfg.Daemon.HTTP)
	assert.Equal(t, "", cfg.Daemon.Image)
	assert.Equal(t, "", cfg.Daemon.DB)
	assert.Equal(t, "", cfg.Daemon.Runtime)
}

func TestLoadGlobalFrom(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config")

	os.WriteFile(configPath, []byte(`
[daemon]
http = "0.0.0.0:3000"
image = "custom:latest"
`), 0644)

	cfg, err := LoadGlobalFrom(configPath)
	require.NoError(t, err)
	assert.Equal(t, "0.0.0.0:3000", cfg.Daemon.HTTP)
	assert.Equal(t, "custom:latest", cfg.Daemon.Image)
	assert.Equal(t, "", cfg.Daemon.Listen) // unset stays empty
}

func TestLoadActiveFlag(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
active = true
`), 0644)

	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.True(t, cfg.Active)
}

func TestLoadActiveFlagDefault(t *testing.T) {
	dir := t.TempDir()

	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.False(t, cfg.Active)
}

func TestLoadOrchestrationConfig(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
[orchestration]
concurrency = 2
stagger_seconds = 3.5
`), 0644)

	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, 2, cfg.Orchestration.Concurrency)
	assert.Equal(t, 3.5, cfg.Orchestration.StaggerSeconds)
}

func TestLoadOrchestrationConfigDefaults(t *testing.T) {
	dir := t.TempDir()

	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, 1, cfg.Orchestration.Concurrency)
	assert.Equal(t, 1.0, cfg.Orchestration.StaggerSeconds)
	assert.False(t, cfg.Orchestration.StopOnError)
	assert.Equal(t, 3, cfg.Orchestration.MaxConsecutiveFailures)
}

func TestLoadOrchestrationStopOnError(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
[orchestration]
stop_on_error = true
concurrency = 1
`), 0644)

	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.True(t, cfg.Orchestration.StopOnError)
	assert.Equal(t, 1, cfg.Orchestration.Concurrency)
}

func TestLoadOrchestrationMaxConsecutiveFailures(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
[orchestration]
max_consecutive_failures = 5
`), 0644)

	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, 5, cfg.Orchestration.MaxConsecutiveFailures)
}

func TestLoadAgentsCodexConfig(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
[agents.codex]
usage_command = "codex usage --last --json"
`), 0644)

	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, "codex usage --last --json", cfg.Agents.Codex.UsageCommand)
}

func TestLoadAgentsCodexConfigDefaults(t *testing.T) {
	dir := t.TempDir()

	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, "", cfg.Agents.Codex.UsageCommand)
}

func TestLoadGitConfig(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
[git]
name = "project-bot"
email = "project-bot@example.com"
`), 0644)

	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, "project-bot", cfg.Git.Name)
	assert.Equal(t, "project-bot@example.com", cfg.Git.Email)
}

func TestLoadGitConfigDefaults(t *testing.T) {
	dir := t.TempDir()

	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, "", cfg.Git.Name)
	assert.Equal(t, "", cfg.Git.Email)
}

// A leftover [help] section is ignored (with a logged warning), not applied:
// no channel integration is configured from it.
func TestLoadHelpSectionIsIgnored(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
[help]
park_after = "10m"
retention  = "48h"

[[help.channel]]
type = "slack"
channel = "#cloche"
`), 0644)

	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)

	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, defaults(), *cfg)
	assert.Contains(t, logged.String(), "[help] section is no longer supported")
}

func TestLoadMergedProjectOverridesGlobal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	globalDir := filepath.Join(home, ".config", "cloche")
	require.NoError(t, os.MkdirAll(globalDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(globalDir, "config"), []byte(`
[git]
name = "global-bot"
email = "global-bot@example.com"
`), 0644))

	projectDir := t.TempDir()
	clocheDir := filepath.Join(projectDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
[git]
email = "project-bot@example.com"
`), 0644))

	cfg, err := LoadMerged(projectDir)
	require.NoError(t, err)
	// Name falls through from global (project didn't set it).
	assert.Equal(t, "global-bot", cfg.Git.Name)
	// Email is overridden by project.
	assert.Equal(t, "project-bot@example.com", cfg.Git.Email)
}

func TestLoadMergedNoFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cfg, err := LoadMerged(t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, "", cfg.Git.Name)
	assert.Equal(t, "", cfg.Git.Email)
}

func TestLoadGlobalFromMissing(t *testing.T) {
	cfg, err := LoadGlobalFrom("/nonexistent/path/config")
	require.NoError(t, err)
	// Returns defaults, no error
	assert.Equal(t, "", cfg.Daemon.HTTP)
}

func TestStateDir(t *testing.T) {
	dir := StateDir()
	assert.Contains(t, dir, ".config/cloche")
	assert.True(t, filepath.IsAbs(dir))
}

func TestEnsureStateDir(t *testing.T) {
	// Override HOME to a temp directory so we don't touch the real home.
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	dir, err := EnsureStateDir()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(tmp, ".config", "cloche"), dir)

	// Directory should exist
	info, err := os.Stat(dir)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

func TestDefaultDBPath(t *testing.T) {
	path := DefaultDBPath()
	assert.Contains(t, path, "cloche.db")
	assert.Contains(t, path, ".config/cloche")
	assert.True(t, filepath.IsAbs(path))
}

func TestDefaultAddr(t *testing.T) {
	addr := DefaultAddr()
	assert.Equal(t, "0.0.0.0:50051", addr)
}

func TestDefaultLogPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLOCHE_LOG", "")
	path := DefaultLogPath()
	assert.Equal(t, filepath.Join(home, ".config", "cloche", "cloched.log"), path)
	assert.True(t, filepath.IsAbs(path))
}

func TestDefaultLogPath_HonorsEnvOverride(t *testing.T) {
	t.Setenv("CLOCHE_LOG", "/tmp/custom-cloched.log")
	assert.Equal(t, "/tmp/custom-cloched.log", DefaultLogPath())
}

func TestWriteGlobalConfigIfAbsent_CreatesFile(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	path, err := WriteGlobalConfigIfAbsent()
	require.NoError(t, err)

	expected := filepath.Join(tmp, ".config", "cloche", "config")
	assert.Equal(t, expected, path)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "localhost:8080")
	assert.Contains(t, string(data), "[daemon]")
}

func TestWriteGlobalConfigIfAbsent_SkipsExistingFile(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	dir := filepath.Join(tmp, ".config", "cloche")
	require.NoError(t, os.MkdirAll(dir, 0755))
	configPath := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(configPath, []byte("custom content"), 0644))

	path, err := WriteGlobalConfigIfAbsent()
	require.NoError(t, err)
	assert.Equal(t, configPath, path)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "custom content", string(data))
}

func TestWriteGlobalConfigIfAbsent_HTTPDefault(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	_, err := WriteGlobalConfigIfAbsent()
	require.NoError(t, err)

	path := filepath.Join(tmp, ".config", "cloche", "config")
	cfg, err := LoadGlobalFrom(path)
	require.NoError(t, err)
	assert.Equal(t, "localhost:8080", cfg.Daemon.HTTP)
}

func TestUndecodedKeys(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0755))

	assert.Nil(t, UndecodedKeys(dir), "missing config.toml has no unknown keys")

	// A misplaced key parses fine and leaves the default in force. A
	// leftover [intent] table (the removed feature) is ignored silently.
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "config.toml"),
		[]byte("active = true\nconcurrency = 2\n\n[intent]\ntoken_budget = 500\nbogus = 1\n"), 0644))
	assert.ElementsMatch(t, []string{"concurrency"}, UndecodedKeys(dir))

	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, 1, cfg.Orchestration.Concurrency, "misplaced key must not have taken effect")
}

func TestLoadGlobalBudget(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config")
	os.WriteFile(configPath, []byte(`
[budget]
usage_percent_per_day = 12.5
grace = "45m"
emergency_overflow = true
`), 0644)

	cfg, err := LoadGlobalFrom(configPath)
	require.NoError(t, err)
	assert.Equal(t, 12.5, cfg.Budget.UsagePercentPerDay)
	assert.Equal(t, "45m", cfg.Budget.Grace)
	assert.True(t, cfg.Budget.EmergencyOverflow)
}

func TestBudgetDefaults(t *testing.T) {
	cfg, err := Load(t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, 0.0, cfg.Budget.UsagePercentPerDay, "no cap unless configured")
	assert.Equal(t, "30m", cfg.Budget.Grace)
	assert.False(t, cfg.Budget.EmergencyOverflow)
}

func TestEmergencyDefaultsOff(t *testing.T) {
	assert.Equal(t, 0, defaults().Orchestration.Emergency)
}

func TestLoadProjectLeftoverAgentTableStillLoads(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "config.toml"), []byte("[agent]\nmode = \"mcp\"\n"), 0644))

	_, err := Load(dir)
	require.NoError(t, err)
}

func TestPidFile_WriteAndRemoveOwn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := PidFilePath()
	assert.Equal(t, filepath.Join(StateDir(), "cloched.pid"), path)

	require.NoError(t, WritePidFile(4242))
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "4242\n", string(b))

	RemovePidFile(4242)
	assert.NoFileExists(t, path)
}

func TestRemovePidFile_LeavesAnotherDaemonsFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, WritePidFile(7))
	RemovePidFile(4242) // an old daemon exiting after its successor started
	assert.FileExists(t, PidFilePath())
}

func TestLogMaxBytes(t *testing.T) {
	cases := map[string]int64{"": 0, "abc": 0, "-5": 0, "0": 0, "1048576": 1048576, " 100 ": 100}
	for in, want := range cases {
		if got := ParseLogMaxBytes(in); got != want {
			t.Errorf("ParseLogMaxBytes(%q) = %d, want %d", in, got, want)
		}
	}
	t.Setenv("CLOCHE_LOG_MAX_BYTES", "2048")
	if LogMaxBytes() != 2048 {
		t.Error("env not read")
	}
	t.Setenv("CLOCHE_LOG_MAX_BYTES", "")
	if LogMaxBytes() != 0 {
		t.Error("unset should disable rotation")
	}
}

func TestMailConfig(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(dir)
	assert.NoError(t, err)
	assert.Equal(t, "", cfg.Mail.Name)

	assert.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	assert.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "config.toml"), []byte("[mail]\nname = \"x\"\n"), 0o644))
	cfg, err = Load(dir)
	assert.NoError(t, err)
	assert.Equal(t, "x", cfg.Mail.Name)
	assert.Empty(t, UndecodedKeys(dir))
}
