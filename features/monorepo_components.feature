Feature: Monorepo components delivered as a subset of a repository
  A project declares [[components]] (named path subsets of one repository) and
  `shared` paths. A task selects them through the usual `repos` field, and its
  container receives the real base commit with only those paths checked out.

  Background:
    Given a monorepo project "mono" with components "billing", "money-lib" and "ledger"
    And "billing" owns "services/billing" and depends on "money-lib"
    And "money-lib" owns "libs/money"
    And "ledger" owns "services/ledger"
    And the repository shares "go.mod"

  # L2
  Scenario: The agent is told which paths it has and what to do when it needs more
    When a task with repos "billing" starts a container
    Then CLOCHE_REPOS lists "billing"
    And CLOCHE_SUBSET_PATHS lists "services/billing", "libs/money" and "go.mod"
    And a prompt using "{{ $subset_paths }}" renders those same paths
    And the prompt preamble tells the agent to end the step in fail naming the path or component it needs
    And the prompt preamble forbids "git sparse-checkout add"

  # L1
  Scenario: The path set is recorded on the attempt and inherited by resume
    Given a task with repos "billing" has an attempt
    Then the attempt records the path set "services/billing", "libs/money" and "go.mod"
    When the attempt is resumed after the config adds "libs/extra" to "billing"
    Then the resumed attempt still has the original path set

  # L1
  Scenario: A component path missing at the base fails the step naming the path
    Given the base commit has no "services/billing"
    When a task with repos "billing" is dispatched
    Then the dispatching step fails naming "services/billing"
    And no container was started
