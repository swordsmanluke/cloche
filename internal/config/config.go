package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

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
	// Shared lists repo-relative paths every component of this repo gets:
	// root build manifests, lockfiles, workspace files. Only used when a task
	// selects a component of the repo.
	Shared []string `toml:"shared"`
}

// ComponentConfig is a named subset of one [[repositories]] entry, declared
// via [[components]]. A task selects it through `repos` like a repository
// name. Unlike repository depends_on, a component's depends_on components are
// part of the repo's one result branch and their edits land.
type ComponentConfig struct {
	Name string `toml:"name"`
	// Repo is the [[repositories]] name the component belongs to.
	Repo string `toml:"repo"`
	// Paths are repo-relative files or directories.
	Paths []string `toml:"paths"`
	// DependsOn names other components of the same repo, resolved transitively.
	DependsOn []string `toml:"depends_on"`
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

// MailConfig is the project's [mail] table.
type MailConfig struct {
	// Name is the project's mailbox. Empty means the repository's name.
	Name string `toml:"name"`
}

// NetworkConfig is the project's [network] table.
type NetworkConfig struct {
	// RecordDomains turns on recording of the host names the project's
	// containers ask to reach. Off by default; with it off nothing is
	// recorded and containers start exactly as without the feature.
	RecordDomains bool `toml:"record_domains"`
}

type Config struct {
	Active        bool                `toml:"active"`
	Daemon        DaemonConfig        `toml:"daemon"`
	Orchestration OrchestrationConfig `toml:"orchestration"`
	Agents        AgentsConfig        `toml:"agents"`
	Git           GitConfig           `toml:"git"`
	Attention     AttentionConfig     `toml:"attention"`
	Budget        BudgetConfig        `toml:"budget"`
	Mail          MailConfig          `toml:"mail"`
	Network       NetworkConfig       `toml:"network"`
	Repositories  []RepositoryConfig  `toml:"repositories"`
	Components    []ComponentConfig   `toml:"components"`
}

func defaults() Config {
	return Config{
		Daemon: DaemonConfig{DiskAlertPercent: 90, WaitAlert: "5m", CPUAlertPercent: 90, MemoryAlertPercent: 90},
		Orchestration: OrchestrationConfig{
			Concurrency:            1,
			StaggerSeconds:         1.0,
			MaxConsecutiveFailures: 3,
		},
		Budget: BudgetConfig{
			Grace: "30m",
		},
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
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil {
		md, err := toml.Decode(string(data), &cfg)
		if err != nil {
			return nil, err
		}
		dropHelpSection(md, path)
	}

	userPath := userConfigPath(projectDir)
	if userPath == "" {
		return &cfg, nil
	}
	udata, err := os.ReadFile(userPath)
	if os.IsNotExist(err) {
		return &cfg, nil
	}
	if err != nil {
		return nil, err
	}
	// Decode the user file over the project's result: BurntSushi/toml leaves
	// keys the file does not mention alone, so a partial file only overrides.
	// Arrays of tables are replaced wholesale by the decoder, so they are
	// merged by name afterwards.
	projRepos, projComps := cfg.Repositories, cfg.Components
	cfg.Repositories, cfg.Components = nil, nil
	md, err := toml.Decode(string(udata), &cfg)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", userPath, err)
	}
	dropHelpSection(md, userPath)
	cfg.Repositories = mergeByName(projRepos, cfg.Repositories, func(r RepositoryConfig) string { return r.Name })
	cfg.Components = mergeByName(projComps, cfg.Components, func(c ComponentConfig) string { return c.Name })
	return &cfg, nil
}

// mergeByName keeps base's order, replaces entries the user redefines by
// name, and appends the user's new entries.
func mergeByName[T any](base, user []T, name func(T) string) []T {
	if len(user) == 0 {
		return base
	}
	out := append([]T(nil), base...)
	for _, u := range user {
		replaced := false
		for i := range out {
			if name(out[i]) == name(u) {
				out[i] = u
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, u)
		}
	}
	return out
}

// warnf reports ambiguous user-directory resolution; a variable so tests can
// capture it.
var warnf = log.Printf

// warnedPlain records the (plain dir, projectDir) pairs already warned about,
// so the plain-dir fallback warning is logged once per pair, not per call.
var (
	warnedMu    sync.Mutex
	warnedPlain = map[[2]string]bool{}
)

// warnPlainOnce reports whether this is the first sighting of the pair.
func warnPlainOnce(plain, projectDir string) bool {
	warnedMu.Lock()
	defer warnedMu.Unlock()
	k := [2]string{plain, projectDir}
	if warnedPlain[k] {
		return false
	}
	warnedPlain[k] = true
	return true
}

// UserDirName is the path-qualified directory name for a project's user
// overrides: <basename>-<first 8 hex of sha256 of the absolute, cleaned path>.
func UserDirName(projectDir string) string {
	p := filepath.Clean(projectDir)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	sum := sha256.Sum256([]byte(p))
	return fmt.Sprintf("%s-%s", filepath.Base(p), hex.EncodeToString(sum[:4]))
}

// UserDirFor returns the user-specific override directory for a project, or ""
// when home is unknown or no directory exists. It prefers the path-qualified
// <home>/.config/cloche/<basename>-<hash> (see UserDirName) and falls back to
// <home>/.config/cloche/<basename>, which is shared by every project with that
// basename, so the fallback logs a warning. Its contents mirror <project>/.cloche.
func UserDirFor(home, projectDir string) string {
	if home == "" || projectDir == "" {
		return ""
	}
	base := filepath.Join(home, ".config", "cloche")
	isDir := func(d string) bool {
		info, err := os.Stat(d)
		return err == nil && info.IsDir()
	}
	name := UserDirName(projectDir)
	if q := filepath.Join(base, name); isDir(q) {
		return q
	}
	plain := filepath.Join(base, filepath.Base(filepath.Clean(projectDir)))
	if !isDir(plain) {
		return ""
	}
	if warnPlainOnce(plain, projectDir) {
		warnf("warning: using user override dir %s, which is shared by every project named %q; rename it to %s to bind it to %s only",
			plain, filepath.Base(plain), name, projectDir)
	}
	return plain
}

// UserDir is UserDirFor with the current user's home directory.
func UserDir(projectDir string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return UserDirFor(home, projectDir)
}

func userConfigPath(projectDir string) string {
	u := UserDir(projectDir)
	if u == "" {
		return ""
	}
	return filepath.Join(u, "config.toml")
}

// dropHelpSection handles a leftover [help] section: the help channel was
// removed (questions go through ask steps), so the section is ignored with a
// warning instead of failing startup.
func dropHelpSection(md toml.MetaData, path string) {
	if !md.IsDefined("help") {
		return
	}
	log.Printf("warning: %s: the [help] section is no longer supported and is ignored; use ask steps for questions", path)
}

// UndecodedKeys reports keys in <projectDir>/.cloche/config.toml that match
// no known setting — typically a key placed in the wrong table (e.g.
// `concurrency = 2` at top level instead of under [orchestration]), which
// toml.Decode otherwise ignores silently, leaving the default in force. A
// leftover [intent] table from the removed Intent Continuity feature is
// ignored silently and not reported.
// Returns nil when the file is absent or fails to parse (Load reports that).
func UndecodedKeys(projectDir string) []string {
	return UndecodedKeysIn(filepath.Join(projectDir, ".cloche", "config.toml"))
}

// UserConfigPath returns the user override config.toml of a project, or ""
// when the user directory is absent. The file itself may not exist.
func UserConfigPath(projectDir string) string { return userConfigPath(projectDir) }

// UndecodedKeysIn is UndecodedKeys for one config file.
func UndecodedKeysIn(path string) []string {
	data, err := os.ReadFile(path)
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
		if k[0] == "intent" {
			continue
		}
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

	md, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return nil, err
	}
	dropHelpSection(md, path)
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

// MailKeyPath is the file holding the daemon's mail key (0600): the root of the
// human proof and the per-run secrets. Containers never get it.
func MailKeyPath() string { return filepath.Join(StateDir(), "mail-key") }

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

// LogMaxBytes returns the daemon log's size limit from CLOCHE_LOG_MAX_BYTES.
// Unset, empty, non-numeric or non-positive means 0: no rotation.
func LogMaxBytes() int64 {
	return ParseLogMaxBytes(os.Getenv("CLOCHE_LOG_MAX_BYTES"))
}

// ParseLogMaxBytes parses a byte count; invalid or non-positive gives 0.
func ParseLogMaxBytes(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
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

// PidFilePath returns where the running daemon records its pid:
// ~/.config/cloche/cloched.pid. `make install` waits on this pid, not on the
// process name, which also matches cloched test processes in dev containers.
func PidFilePath() string {
	return filepath.Join(StateDir(), "cloched.pid")
}

// WritePidFile records pid in PidFilePath.
func WritePidFile(pid int) error {
	if _, err := EnsureStateDir(); err != nil {
		return err
	}
	return os.WriteFile(PidFilePath(), []byte(strconv.Itoa(pid)+"\n"), 0o644)
}

// RemovePidFile deletes the pid file only if it still names pid, so a daemon
// that exits late does not remove its successor's file.
func RemovePidFile(pid int) {
	b, err := os.ReadFile(PidFilePath())
	if err != nil || strings.TrimSpace(string(b)) != strconv.Itoa(pid) {
		return
	}
	_ = os.Remove(PidFilePath()) // best effort: a stale file is ignored, since readers check the pid is alive
}
