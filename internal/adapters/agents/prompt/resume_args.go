package prompt

import (
	"path/filepath"
	"strings"
)

// ResumeConfig overrides how an agent is told to continue a prior
// conversation. Each field is a whitespace-separated argument template.
// ByID may contain {session}, replaced with the captured session id.
// Empty fields fall back to defaultResumeConfigs, then to "-c".
type ResumeConfig struct {
	ByID   string // resume a specific session, e.g. "--resume {session}"
	Latest string // continue the latest conversation, e.g. "-c"
}

const sessionPlaceholder = "{session}"

// Step config keys that set ResumeConfig for a step.
const (
	resumeArgsKey   = "resume_args"
	continueArgsKey = "continue_args"
)

// defaultResumeConfigs holds built-in syntax per agent command name.
var defaultResumeConfigs = map[string]ResumeConfig{
	"claude": {ByID: "--resume " + sessionPlaceholder, Latest: "-c"},
}

func resumeConfigFrom(stepConfig map[string]string) ResumeConfig {
	return ResumeConfig{
		ByID:   strings.TrimSpace(stepConfig[resumeArgsKey]),
		Latest: strings.TrimSpace(stepConfig[continueArgsKey]),
	}
}

// resumeArgs returns the arguments that make command continue a prior
// conversation: the by-id syntax when sessionID is known and a by-id syntax
// exists, otherwise the continue-latest syntax ("-c" unless configured).
func resumeArgs(command, sessionID string, cfg ResumeConfig, discovered []string) []string {
	def := defaultResumeConfigs[filepath.Base(command)]
	byID, latest := cfg.ByID, cfg.Latest
	if byID == "" {
		byID = def.ByID
	}
	if len(discovered) > 0 {
		// Explicit config wins; otherwise the agent's own report replaces
		// the built-in defaults for both by-id and latest.
		if cfg.ByID != "" && sessionID != "" {
			return strings.Fields(strings.ReplaceAll(cfg.ByID, sessionPlaceholder, sessionID))
		}
		if cfg.Latest != "" {
			return strings.Fields(cfg.Latest)
		}
		return discovered
	}
	if latest == "" {
		latest = def.Latest
	}
	if latest == "" {
		latest = "-c"
	}
	if sessionID != "" && byID != "" {
		return strings.Fields(strings.ReplaceAll(byID, sessionPlaceholder, sessionID))
	}
	return strings.Fields(latest)
}
