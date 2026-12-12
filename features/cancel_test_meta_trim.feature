Feature: Cancel test meta cleanup feature stays cheap and meaningful
  The cancel_test_meta_cleanup feature must not run a nested go test or pass
  vacuously. The slow-shell cancel case is covered by the table-driven
  subtests in the generic adapter's own go test.

  Scenario: The meta cleanup feature does not shell out to a nested go test
    When the maintainer reads the cancel test meta cleanup feature and its step definitions
    Then they never start a nested go test process
    And they never parse go test output with a regular expression

  Scenario: The meta cleanup feature has no scenarios about files that no longer exist
    When the maintainer reads the cancel test meta cleanup feature and its step definitions
    Then none of its scenarios inspect the removed cancel test deflake files

  Scenario: The meta cleanup feature keeps only the cheap env hook and cancel checks
    When the maintainer reads the scenario names of the cancel test meta cleanup feature
    Then it has exactly a scenario that the pid file delay env hook is gone and a scenario that the generic adapter cancel feature keeps its cancel-kills-child scenario

  Scenario: The pid file delay env hook is still gone from tracked files (guard)
    When the maintainer searches git tracked files for the pid file delay hook name outside the meta cleanup feature files
    Then no tracked file outside those files contains the hook name

  Scenario: The generic adapter cancel feature keeps its cancel-kills-child scenario (guard)
    When the maintainer reads the generic adapter cancel feature
    Then it has a scenario that cancels a step and checks its child processes are killed
