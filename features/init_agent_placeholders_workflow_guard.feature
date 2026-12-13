Feature: cloche init does not let the placeholder fill overwrite a workflow that has no placeholders

  Scenario: A bogus workflow in the fill answer does not replace the agent-built workflow
    Given a guard project with a go.mod file and agent material under ".claude/commands/"
    And a guard stub agent that builds a valid workflow without placeholders and answers the fill request with a bogus ".cloche/develop.cloche" and a completed Dockerfile
    When the user runs "cloche init --new" in a terminal and picks the guard stub agent
    Then the guard project workflow is exactly what the agent built
    And the guard project workflow passes "cloche validate"
    And the guard stub agent was asked to fill placeholders once

  Scenario: The Dockerfile is still filled when the fill answer also carries a bogus workflow
    Given a guard project with a go.mod file and agent material under ".claude/commands/"
    And a guard stub agent that builds a valid workflow without placeholders and answers the fill request with a bogus ".cloche/develop.cloche" and a completed Dockerfile
    When the user runs "cloche init --new" in a terminal and picks the guard stub agent
    Then the guard project Dockerfile no longer contains "TODO(cloche-init)"
