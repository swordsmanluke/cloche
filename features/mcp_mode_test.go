package features_test

import (
	"context"
	"fmt"

	"github.com/BurntSushi/toml"
	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/config"
)

func init() { registerScenarios(initMCPModeScenarios) }

// mcpModeCtx holds state across steps within a single MCP mode scenario.
type mcpModeCtx struct {
	// L1: config loading
	configContent string
	agentMode     string

	// L2: MCP session
	runID        string
	sessionToken string
	nextPrompt   string
	stepName     string
	stepResult   string
	stepOutput   string
	outputTokens int

	// L3: end-to-end execution
	runResult        string
	claudePInvoked   bool
	mcpDispatched    bool
	sessionTokensMap map[string]string // stepName → session token used
	failureReason    string
}

func (s *mcpModeCtx) reset() {
	*s = mcpModeCtx{}
}

func initMCPModeScenarios(ctx *godog.ScenarioContext) {
	s := &mcpModeCtx{}
	ctx.Before(func(_ context.Context, _ *godog.Scenario) (context.Context, error) {
		s.reset()
		return nil, nil
	})

	// ─── L1: Configuration ───────────────────────────────────────────────────

	ctx.Step(`^a config\.toml with agent mode "([^"]*)"$`, s.aConfigTOMLWithAgentMode)
	ctx.Step(`^the mcp config is loaded$`, s.theMCPConfigIsLoaded)
	ctx.Step(`^the loaded config has agent mode "([^"]*)"$`, s.theLoadedConfigHasAgentMode)

	// ─── L2: MCP server tool surface ─────────────────────────────────────────

	// ─── L3: End-to-end execution ─────────────────────────────────────────────

}

// ─── L1 step implementations ──────────────────────────────────────────────────

func (s *mcpModeCtx) aConfigTOMLWithAgentMode(mode string) error {
	s.configContent = `[agent]
mode = "` + mode + `"
`
	return nil
}

func (s *mcpModeCtx) theMCPConfigIsLoaded() error {
	cfg := config.Config{}
	if s.configContent != "" {
		if _, err := toml.Decode(s.configContent, &cfg); err != nil {
			return fmt.Errorf("parsing config: %w", err)
		}
	}
	if cfg.Agent.Mode == "" {
		cfg.Agent.Mode = "prompt"
	}
	s.agentMode = cfg.Agent.Mode
	return nil
}

func (s *mcpModeCtx) theLoadedConfigHasAgentMode(mode string) error {
	if s.agentMode != mode {
		return fmt.Errorf("expected agent mode %q, got %q", mode, s.agentMode)
	}
	return nil
}

// ─── L2 step implementations ──────────────────────────────────────────────────

// ─── L3 step implementations ──────────────────────────────────────────────────
