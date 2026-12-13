Feature: MCP mode — inverted-control interactive agent execution

  When a project or run is configured for MCP mode, Cloche exposes an MCP server
  that an interactive Claude client connects to. Prompt steps are dispatched to
  the waiting client instead of launching a headless `claude -p` process. Script
  steps are unaffected. Results, token usage, and streamed logs flow back through
  the MCP submit-result tool.

  # ─── L1: Configuration ───────────────────────────────────────────────────────

  Scenario: MCP mode can be enabled in project config
    Given a config.toml with agent mode "mcp"
    When the mcp config is loaded
    Then the loaded config has agent mode "mcp"
