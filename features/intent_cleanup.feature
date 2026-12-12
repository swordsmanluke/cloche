Feature: Intent data and the intent-ab experiment are removed from the repository
  After the intent engine is gone, nothing it left behind remains in the repo,
  while the design history is preserved.

  Scenario: The intent requirements directory is gone
    Given the repository's tracked files
    Then no tracked file lives under ".cloche/intent/"

  Scenario: The intent-ab experiment is gone
    Given the repository's tracked files
    Then no tracked file lives under "experiments/intent-ab/"

  Scenario: The intent retirement feature is gone
    Given the repository's tracked files
    Then "features/intent_dra_retirement.feature" is not tracked
    And "features/intent_dra_retirement_test.go" is not tracked

  Scenario: The repo's own config has no intent table
    Given the repository's ".cloche/config.toml"
    Then it has no "[intent]" table

  Scenario: Workflows, prompts and scripts do not use intent
    Given the repository's tracked files under ".cloche/"
    Then none of them runs "cloche intent"
    And none of them refers to ".cloche/intent" or "experiments/intent-ab"

  Scenario: Build targets and CI do not build or run the experiment
    Given the repository's Makefile and CI configuration
    Then neither refers to "intent-ab"

  Scenario: Ignore files carry no intent-only entries
    Given the repository's ".gitignore" and ".dockerignore"
    Then neither contains entries for the intent index or embedding caches

  Scenario: Intent design documents are kept as history
    Given the repository's tracked files
    Then at least one tracked file under "docs/plans/" has "intent" in its name

  Scenario: The remaining test suites still pass
    Given the intent leftovers have been removed
    When the Go tests and the feature suites are run
    Then they pass
