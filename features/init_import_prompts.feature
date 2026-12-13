Feature: cloche init builds an initial workflow from existing agent prompts and skills

  Scenario: Interactive init --new offers to build the workflow and asks which agent to use
    Given a project directory with a git repository containing ".claude/commands/review.md" and "AGENTS.md"
    And a stub agent named "claude" and a stub agent named "codex" are on PATH
    When the user runs "cloche init --new" in a terminal and accepts the workflow offer
    Then init offers to build the initial workflow from the existing agent material
    And init prompts for which agent to use listing "claude" and "codex"
    And init does not list agents that are not on PATH

  Scenario: The agent session is given the search paths and a progress bar is shown
    Given a project directory with a git repository containing ".claude/commands/review.md" and "AGENTS.md"
    And a stub agent named "claude" is on PATH that records its prompt and takes a moment to finish
    When the user runs "cloche init --new" in a terminal and picks "claude"
    Then the stub agent prompt lists "AGENTS.md", "CLAUDE.md", ".claude/skills/", ".claude/commands/", ".claude/agents/", ".codex/prompts/", ".agents/skills/", ".cursor/rules/" and ".cursorrules"
    And the stub agent prompt does not mention GitHub Copilot paths
    And a progress indicator is displayed while the agent session runs

  Scenario: Non-interactive init skips the agent path and names the generate-only command
    Given a project directory with a git repository containing ".claude/commands/review.md"
    And a stub agent named "claude" is on PATH that records its invocations
    When the user runs "cloche init --new --non-interactive"
    Then the stub agent was never invoked
    And init does not ask which agent to use
    And the output names the command "cloche init-workflow"
    And the standard scaffold is written

  Scenario: Plain init stays registration-only and prints a hint when it finds agent material
    Given a project directory with a git repository containing ".claude/commands/review.md"
    And a stub agent named "claude" is on PATH that records its invocations
    When the user runs "cloche init" in a terminal
    Then the stub agent was never invoked
    And the output hints at "cloche init-workflow"
    And no workflow files are generated

  Scenario: The agent builds a workflow from used prompts and the result is left uncommitted
    Given a project directory with a git repository containing ".claude/commands/review.md" and ".claude/skills/lint/SKILL.md"
    And a stub agent that copies the review command and the lint skill and writes a valid workflow using them
    When the user runs "cloche init --new" in a terminal and picks the stub agent
    Then ".cloche/prompts/claude_commands/" contains "review.md"
    And ".cloche/prompts/claude_skills/lint/" contains "SKILL.md"
    And the generated workflow parses successfully
    And the scaffold files are left uncommitted
    And init makes no scaffold commit
    And the output tells the user to review with git and commit because containers only see committed files

  Scenario: An invalid generated workflow is discarded and the standard scaffold is used
    Given a project directory with a git repository containing ".claude/commands/review.md"
    And a stub agent that writes a workflow the parser rejects
    And the project already has a user-edited file under ".cloche/"
    When the user runs "cloche init --new" in a terminal and picks the stub agent
    Then init warns that the generated workflow is invalid
    And the invalid workflow is not kept
    And the standard scaffold workflow is in place
    And the user-edited file under ".cloche/" is unchanged

  Scenario: The agent session is stopped after 10 minutes and init falls back to the scaffold
    Given a project directory with a git repository containing ".claude/commands/review.md"
    And a stub agent that never exits
    And the agent session clock can be advanced
    When the user runs "cloche init --new" in a terminal and picks the stub agent
    And 10 minutes pass
    Then the stub agent process has been stopped
    And init warns that the agent timed out
    And the standard scaffold is written and no existing ".cloche/" file is overwritten
