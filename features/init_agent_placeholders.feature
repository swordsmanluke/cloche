Feature: cloche init fills the TODO(cloche-init) placeholders after the agent builds the workflow

  Scenario: Placeholders in the Dockerfile are filled after a successful agent build
    Given a placeholder project with a go.mod file and agent material under ".claude/commands/"
    And a placeholder stub agent that builds a valid workflow and, when asked to fill placeholders, replaces them in ".cloche/Dockerfile"
    When the user runs "cloche init --new" in a terminal and picks the placeholder stub agent
    Then the placeholder project workflow parses
    And ".cloche/Dockerfile" no longer contains "TODO(cloche-init)"
    And the placeholder stub agent was asked to fill placeholders after the build

  Scenario: Placeholders in the workflow and implement prompt are also resolved
    Given a placeholder project with a go.mod file and agent material under ".claude/commands/"
    And a placeholder stub agent that builds a valid workflow and, when asked to fill placeholders, replaces them everywhere
    When the user runs "cloche init --new" in a terminal and picks the placeholder stub agent
    Then no file under ".cloche/" outside "docs/" contains "TODO(cloche-init)"

  Scenario: Filling placeholders only touches the allow-listed init files
    Given a placeholder project with a go.mod file and agent material under ".claude/commands/"
    And a placeholder stub agent that also tries to write to "README.md" and ".cloche/prompts/claude_commands/review.md"
    When the user runs "cloche init --new" in a terminal and picks the placeholder stub agent
    Then "README.md" is unchanged
    And ".cloche/prompts/claude_commands/review.md" is unchanged from what the build produced

  Scenario: A failed agent build still falls back to the scaffold and placeholder filling as before
    Given a placeholder project with a go.mod file and agent material under ".claude/commands/"
    And a placeholder stub agent that writes a workflow the parser rejects
    When the user runs "cloche init --new" in a terminal and picks the placeholder stub agent
    Then init reports the placeholder-run workflow as invalid
    And the scaffold workflow is used for the placeholder project
    And ".cloche/Dockerfile" no longer contains "TODO(cloche-init)"

  Scenario: The agent is not asked to fill placeholders with --no-llm
    Given a placeholder project with a go.mod file and agent material under ".claude/commands/"
    And a placeholder stub agent that builds a valid workflow
    When the user runs "cloche init --new --no-llm" in a terminal and picks the placeholder stub agent
    Then the placeholder stub agent was never asked to fill placeholders
