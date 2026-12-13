Feature: The self-review agent is handed its repo, base branch and diff in a context file
  The vertical self-review agent starts in /workspace, where there is no git
  repo, and spends tool calls finding repos/cloche, the base branch and the
  diff. A script step before self-review in implement-vertical-layer writes a
  context file with the repo directory, layer branch, base branch, diff stat
  and test command. The self-review prompt tells the agent to read it first and
  to cd into the repo.

  Scenario: A script step writes the context file right before self-review
    Given the implement-vertical-layer workflow in .cloche/vertical.cloche
    Then a script step runs between test:success and self-review
    And that step's result is not fatal: both its success and fail results lead to self-review

  Scenario: The context file names the repo, layer branch, base branch, diff stat and test command
    Given a repo with a layer branch that has commits on top of its base branch
    When the context script runs
    Then the context file contains the repo directory
    And the context file contains the layer branch name
    And the context file contains the base branch name
    And the context file contains the non-empty diff stat of the layer against its base
    And the context file contains the test command

  Scenario: The self-review prompt tells the agent to read the context file and cd into the repo
    Given the self-review prompt
    Then it tells the agent to read the context file first
    And it tells the agent to cd into the repo directory named there

  Scenario: The self-review prompt keeps the old fallback for a missing context file
    Given the self-review prompt
    Then it still tells the agent how to find the base branch and diff when the context file is missing or unusable

  Scenario: The script does not abort the workflow when it cannot build the context
    Given a repo whose base branch does not exist
    When the context script runs
    Then the script exits successfully
    And the context file is absent or marked unusable

  Scenario: An empty diff stat is treated as unusable
    Given a repo with a layer branch identical to its base branch
    When the context script runs
    Then the script exits successfully
    And the context file is absent or marked unusable
