package config

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

type DaemonConfig struct {
	Listen     string `toml:"listen"`
	HTTP       string `toml:"http"`
	Debug      string `toml:"debug"`
	Image      string `toml:"image"`
	DB         string `toml:"db"`
	Runtime    string `toml:"runtime"`
	AgentPath  string `toml:"agent_path"`
	LLMCommand string `toml:"llm_command"`
	// DiskAlertPercent is the Status page's Disk warning threshold: the Disk
	// widget turns to warn when the data directory's filesystem is more than
	// this percent used. Default 90.
	DiskAlertPercent int `toml:"disk_alert_percent"`
	// The dotted alert thresholds of the Trends page's Engine capacity and
	// Host cards, besides disk_alert_percent. Zero means the default.
	SlotsAlert         int     `toml:"slots_alert"`          // busy slots; default the slot limit
	QueueAlert         int     `toml:"queue_alert"`          // queued runs; default the slot limit
	WaitAlert          string  `toml:"wait_alert"`           // wait for a slot, e.g. "5m" (default)
	CPUAlertPercent    int     `toml:"cpu_alert_percent"`    // default 90
	MemoryAlertPercent int     `toml:"memory_alert_percent"` // default 90
	LoadAlert          float64 `toml:"load_alert"`           // load average; default the CPU core count
}

type OrchestrationConfig struct {
	Concurrency            int     `toml:"concurrency"`
	Emergency              int     `toml:"emergency"` // urgent tasks that may launch above concurrency (default 0 = off)
	StaggerSeconds         float64 `toml:"stagger_seconds"`
	DedupSeconds           float64 `toml:"dedup_seconds"`            // dedup window for task assignment (default: 300)
	StopOnError            bool    `toml:"stop_on_error"`            // halt orchestration loop on unrecovered error
	MaxConsecutiveFailures int     `toml:"max_consecutive_failures"` // halt loop after N consecutive failures (default: 3, must be > 0)
}

type AgentCodexConfig struct {
	UsageCommand string `toml:"usage_command"`
}

type AgentsConfig struct {
	Codex AgentCodexConfig `toml:"codex"`
}

// AgentConfig controls how prompt steps are dispatched.
// Mode "prompt" (default) launches a headless claude -p process;
// mode "mcp" parks prompt steps until an MCP client claims and completes them.
type AgentConfig struct {
	Mode string `toml:"mode"` // "prompt" (default) or "mcp"
}

// HelpConfig controls the help channel: how long an AskHelp call blocks in
// place before parking (parking itself lands in a later phase), how long
// archived threads are retained before the daemon's daily sweep deletes them,
// and which user-side HelpChannel integrations (e.g. Slack) are configured.
type HelpConfig struct {
	ParkAfter string              `toml:"park_after"` // duration string, e.g. "5m"; default 5m
	Retention string              `toml:"retention"`  // duration string, e.g. "720h"; default 720h (30 days)
	Channels  []HelpChannelConfig `toml:"channel"`    // [[help.channel]] entries; unknown Type fails daemon start
}

// HelpChannelConfig configures one user-side HelpChannel integration.
// Corresponds to a `[[help.channel]]` table in the daemon config, e.g.:
//
//	[[help.channel]]
//	type          = "slack"
//	channel       = "#cloche"
//	token_env     = "SLACK_BOT_TOKEN"
//	app_token_env = "SLACK_APP_TOKEN"
type HelpChannelConfig struct {
	Type        string `toml:"type"` // "slack" (only supported type so far)
	Channel     string `toml:"channel"`
	TokenEnv    string `toml:"token_env"`
	AppTokenEnv string `toml:"app_token_env"`
	// ChannelMap optionally routes distinct cloche channels (project names) to
	// distinct Slack channels, e.g. { mazd = "#mazd-cloche" }. Cloche channels
	// absent from the map fall back to Channel.
	ChannelMap map[string]string `toml:"channel_map"`
}

// GitConfig controls the git identity used for cloche-authored commits
// (extraction commits and scaffolded merge scripts). When unset, commits
// fall back to the built-in "cloche <cloche@local>" identity. SSHKey is a
// path to a private key used for git push in workflow scripts; the host
// executor composes it into CLOCHE_GIT_SSH_COMMAND for scripts to consume.
type GitConfig struct {
	Name   string `toml:"name"`
	Email  string `toml:"email"`
	SSHKey string `toml:"ssh_key"`
}

// RepositoryConfig describes a repository entry declared in a project's
// .cloche/config.toml via [[repositories]]. Path is stored as declared
// (relative to the project root).
type RepositoryConfig struct {
	Name string `toml:"name"`
	Path string `toml:"path"`
	URL  string `toml:"url"`
	// DependsOn names repos this one needs to build or run. A run selecting
	// this repo also gets them in its container; they get no result branch
	// unless also selected.
	DependsOn []string `toml:"depends_on"`
}

// IntentConfig controls the intent-continuity feature (see
// docs/plans/2026-09-13-intent-continuity-design.md). Embedder pins the
// adapter-chain resolution in internal/intent/embed to a specific adapter
// name ("onnx", "ollama", "keyword"); empty uses the default chain. Model
// overrides the onnx adapter's model (default all-MiniLM-L6-v2; e.g.
// EmbeddingGemma-300M for projects that want it); empty uses the default.
// Embedder is wired into embed.Resolve via internal/host and the daemon's
// gRPC executor. Model is not yet wired from config — the onnx adapter
// currently reads its override via the CLOCHE_INTENT_MODEL env var directly.
// ScanAfterTasks opts a project into an incremental intent-scan run after
// each task's main orchestration attempt succeeds; default on (set to false
// in a project's config.toml to opt out). TokenBudget overrides
// intent.Select's default selection budget (~2000); zero means "use the
// default". Inject == "off" disables auto-prepend project-wide
// (per-step/workflow `intent_tracking = false` also opts out).
type IntentConfig struct {
	Embedder       string `toml:"embedder"`
	Model          string `toml:"model"`
	ScanAfterTasks bool   `toml:"scan_after_tasks"`
	TokenBudget    int    `toml:"token_budget"`
	Inject         string `toml:"inject"`
}

// AttentionConfig controls the "Needs you" attention derivation (see
// internal/attention): the per-project list of items that require human
// action — parked runs, stale tracker claims, repeated task failures,
// long-running polls, and repeated built-in workflow failures.
// RepeatFailureThreshold is the number of consecutive failed attempts (for a
// task) or failed runs (for a built-in workflow, within
// BuiltinFailureWindow) before flagging it; default 3. LongPollThreshold and
// BuiltinFailureWindow are duration strings (e.g. "2h", "24h"); empty uses
// the package default.
//
// RefreshInterval and MaxParallelRefresh configure the daemon-wide
// background attention cache (see internal/attention.Cache) rather than a
// single project's derivation, so they're only read from the global daemon
// config (~/.config/cloche/config), not a project's .cloche/config.toml.
// RefreshInterval is a duration string (default "60s"); MaxParallelRefresh
// bounds how many projects refresh concurrently (default 4).
type AttentionConfig struct {
	RepeatFailureThreshold int    `toml:"repeat_failure_threshold"`
	LongPollThreshold      string `toml:"long_poll_threshold"`
	BuiltinFailureWindow   string `toml:"builtin_failure_window"`
	RefreshInterval        string `toml:"refresh_interval"`
	MaxParallelRefresh     int    `toml:"max_parallel_refresh"`
}

// BudgetConfig is the daemon-wide daily usage cap (one cap for the daemon,
// not per project), read only from the global daemon config. See
// docs/USAGE.md "[budget]". UsagePercentPerDay is the share of the weekly
// usage allowance that may be used per day; 0 (the default) disables the
// budget. Grace is a duration string: how long runs in flight may continue
// once the cap is hit before they are parked. EmergencyOverflow is read by
// the orchestration loop (urgent tasks launch past the cap); the budget gate
// itself ignores it.
//
// The allowance is read from Claude Code's /usage figure (see
// docs/plans/spikes/2026-11-usage-allowance.md), so no token-estimate
// settings (weekly allowance size, per-model weights) exist.
type BudgetConfig struct {
	UsagePercentPerDay float64 `toml:"usage_percent_per_day"`
	Grace              string  `toml:"grace"`
	EmergencyOverflow  bool    `toml:"emergency_overflow"`
}

// DRAConfig configures DRA wake-up triggers (see docs/dras.md). Heartbeat is
// a duration string: how long a DRA may go without any wake-up before a
// heartbeat wakes it (default 4h; "0" or "off" disables). Set per project.
type DRAConfig struct {
	Heartbeat string `toml:"heartbeat"`
}

// HeartbeatInterval parses Heartbeat; an unparsable value gives the default.
func (c DRAConfig) HeartbeatInterval() time.Duration {
	h := strings.TrimSpace(c.Heartbeat)
	if h == "" {
		return 4 * time.Hour
	}
	if h == "off" || h == "0" {
		return 0
	}
	d, err := time.ParseDuration(h)
	if err != nil || d < 0 {
		return 4 * time.Hour
	}
	return d
}

type Config struct {
	Active        bool                `toml:"active"`
	Daemon        DaemonConfig        `toml:"daemon"`
	Orchestration OrchestrationConfig `toml:"orchestration"`
	Agents        AgentsConfig        `toml:"agents"`
	Agent         AgentConfig         `toml:"agent"`
	Git           GitConfig           `toml:"git"`
	Help          HelpConfig          `toml:"help"`
	Intent        IntentConfig        `toml:"intent"`
	Attention     AttentionConfig     `toml:"attention"`
	Budget        BudgetConfig        `toml:"budget"`
	DRAs          DRAConfig           `toml:"dras"`
	Repositories  []RepositoryConfig  `toml:"repositories"`
	Questions     QuestionsConfig     `toml:"questions"`
}

// QuestionsConfig is the [questions] table in a project's config.toml.
type QuestionsConfig struct {
	// Judge starts the built-in judge after `cloche questions ask` (default
	// true). Set `judge = false` to opt the project out.
	Judge bool `toml:"judge"`
}

func defaults() Config {
	return Config{
		Daemon: DaemonConfig{DiskAlertPercent: 90, WaitAlert: "5m", CPUAlertPercent: 90, MemoryAlertPercent: 90},
		Agent: AgentConfig{
			Mode: "prompt",
		},
		Orchestration: OrchestrationConfig{
			Concurrency:            1,
			StaggerSeconds:         1.0,
			MaxConsecutiveFailures: 3,
		},
		Help: HelpConfig{
			ParkAfter: "5m",
			Retention: "720h",
		},
		Intent: IntentConfig{
			ScanAfterTasks: true,
		},
		Budget: BudgetConfig{
			Grace: "30m",
		},
		Questions: QuestionsConfig{Judge: true},
		Attention: AttentionConfig{
			RepeatFailureThreshold: 3,
			LongPollThreshold:      "2h",
			BuiltinFailureWindow:   "24h",
			RefreshInterval:        "60s",
			MaxParallelRefresh:     4,
		},
	}
}

// Load reads a per-project config from <projectDir>/.cloche/config.toml.
func Load(projectDir string) (*Config, error) {
	cfg := defaults()
	path := filepath.Join(projectDir, ".cloche", "config.toml")

	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &cfg, nil
	}
	if err != nil {
		return nil, err
	}

	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// UndecodedKeys reports keys in <projectDir>/.cloche/config.toml that match
// no known setting — typically a key placed in the wrong table (e.g.
// `scan_after_tasks = false` at top level instead of under [intent]), which
// toml.Decode otherwise ignores silently, leaving the default in force.
// Returns nil when the file is absent or fails to parse (Load reports that).
func UndecodedKeys(projectDir string) []string {
	data, err := os.ReadFile(filepath.Join(projectDir, ".cloche", "config.toml"))
	if err != nil {
		return nil
	}
	cfg := defaults()
	md, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return nil
	}
	var keys []string
	for _, k := range md.Undecoded() {
		keys = append(keys, k.String())
	}
	return keys
}

// LoadGlobal reads the global daemon config from ~/.config/cloche/config.
// Returns defaults if the file does not exist.
func LoadGlobal() (*Config, error) {
	cfg := defaults()

	home, err := os.UserHomeDir()
	if err != nil {
		return &cfg, nil
	}

	path := filepath.Join(home, ".config", "cloche", "config")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &cfg, nil
	}
	if err != nil {
		return nil, err
	}

	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// LoadMerged returns a Config where global values are overlaid by per-project
// values. Project settings win when set (non-zero for strings/ints/bools).
// Missing files are treated as empty overlays.
func LoadMerged(projectDir string) (*Config, error) {
	global, err := LoadGlobal()
	if err != nil {
		return nil, err
	}
	project, err := Load(projectDir)
	if err != nil {
		return nil, err
	}
	mergeInto(global, project)
	return global, nil
}

// mergeInto overlays non-zero fields from src onto dst. Currently only fields
// that can be meaningfully overridden per-project are merged here; extend as
// new overrideable settings are added.
func mergeInto(dst, src *Config) {
	if src.Git.Name != "" {
		dst.Git.Name = src.Git.Name
	}
	if src.Git.Email != "" {
		dst.Git.Email = src.Git.Email
	}
	if src.Git.SSHKey != "" {
		dst.Git.SSHKey = src.Git.SSHKey
	}
}

// StateDir returns the path to ~/.config/cloche/ and ensures it exists.
// Falls back to a temp directory if the home directory cannot be determined.
func StateDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "cloche")
	}
	return filepath.Join(home, ".config", "cloche")
}

// EnsureStateDir creates the state directory if it doesn't exist.
func EnsureStateDir() (string, error) {
	dir := StateDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	return dir, nil
}

// SignalTokenDir returns the directory holding the per-project bearer tokens
// for the signals endpoint: ~/.config/cloche/signal-tokens. Created 0700 on
// first write; the daemon and `cloche signals token` share it.
func SignalTokenDir() string {
	return filepath.Join(StateDir(), "signal-tokens")
}

// DefaultDBPath returns the default database path: ~/.config/cloche/cloche.db
func DefaultDBPath() string {
	return filepath.Join(StateDir(), "cloche.db")
}

// DefaultAddr returns the default gRPC listen address. Binds to all interfaces
// so in-container agents can reach the daemon via host.docker.internal.
func DefaultAddr() string {
	return "0.0.0.0:50051"
}

// DefaultLogPath returns the default path for the daemon's stdout/stderr log:
// ~/.config/cloche/cloched.log. Honors CLOCHE_LOG if set, so `cloche shutdown
// --restart` and `cloched` agree on where daemon output goes.
func DefaultLogPath() string {
	if p := os.Getenv("CLOCHE_LOG"); p != "" {
		return p
	}
	return filepath.Join(StateDir(), "cloched.log")
}

// defaultGlobalConfigContent is written to ~/.config/cloche/config on first init.
var defaultGlobalConfigContent = `# Cloche global daemon configuration
# This file is read by cloched on startup.
# Override any setting with environment variables (CLOCHE_HTTP, CLOCHE_ADDR, etc.).

[daemon]
# gRPC listen address
# listen = "0.0.0.0:50051"

# Web dashboard — comment out to disable
http = "localhost:8080"

# SQLite database path
# db = "~/.config/cloche/cloche.db"

# Alert thresholds of the web dashboard (disk_alert_percent also warns on the
# Status page; the others are the dotted lines on the Trends page).
# disk_alert_percent = 90
# cpu_alert_percent = 90
# memory_alert_percent = 90
# wait_alert = "5m"      # wait for a slot
# slots_alert = 0        # busy slots; 0 = the slot limit
# queue_alert = 0        # queued runs; 0 = the slot limit
# load_alert = 0         # load average; 0 = CPU core count

# Git identity used for cloche-authored commits (container extraction and
# scaffolded merge scripts). When unset, commits attribute to "cloche
# <cloche@local>". Per-project overrides go in <project>/.cloche/config.toml.
# [git]
# name = "cloche-bot"
# email = "cloche-bot@users.noreply.github.com"
# ssh_key = "~/.ssh/cloche_bot"  # used by workflow scripts that push

# Daily usage cap for the whole daemon: the share of the weekly usage allowance
# (the figure behind Claude Code's /usage) that may be used per day. Over the
# cap, no new runs launch; runs in flight are parked after "grace".
# [budget]
# usage_percent_per_day = 10
# grace = "30m"
# emergency_overflow = false   # true: emergency tasks may launch past the cap
#                              # (needs [orchestration] emergency > 0 in the project)

# Help channel: agent questions always flow via "cloche threads"; configuring
# a channel below also delivers them to it (e.g. Slack via Socket Mode).
# [[help.channel]]
# type          = "slack"
# channel       = "#cloche"           # default Slack channel
# token_env     = "SLACK_BOT_TOKEN"   # env var holding the bot token (xoxb-...)
# app_token_env = "SLACK_APP_TOKEN"   # env var holding the app-level token (xapp-...)
# [help.channel.channel_map]          # optional: route cloche channels to distinct Slack channels
# mazd = "#mazd-cloche"
`

// WriteGlobalConfigIfAbsent creates ~/.config/cloche/config with default values
// if the file does not already exist. Returns the path of the config file.
func WriteGlobalConfigIfAbsent() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".config", "cloche")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "config")
	if _, err := os.Stat(path); err == nil {
		return path, nil // already exists
	}
	if err := os.WriteFile(path, []byte(defaultGlobalConfigContent), 0644); err != nil {
		return "", err
	}
	return path, nil
}

// LoadGlobalFrom reads the global config from a specific path.
// Useful for testing.
func LoadGlobalFrom(path string) (*Config, error) {
	cfg := defaults()

	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &cfg, nil
	}
	if err != nil {
		return nil, err
	}

	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}
