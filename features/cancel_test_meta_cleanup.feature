Feature: Remove the env-var hook from the cancel test
  The slow-shell cancel case runs as a table-driven subtest in the generic
  adapter's own go test, so no environment variable is needed.

  Scenario: The env-var pid file delay hook is gone
    When the maintainer searches tracked files for "CLOCHE_TEST_PIDFILE_DELAY"
    Then no tracked file mentions it

  Scenario: The generic adapter cancel feature keeps its cancel-kills-child scenario
    When the maintainer reads the generic adapter cancel feature
    Then it has a scenario that cancels a step and checks its child processes are killed
