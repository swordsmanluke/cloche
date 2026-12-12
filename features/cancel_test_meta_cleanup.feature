Feature: Remove brittle meta-tests for the deflaked cancel test
  The cancel-test deflake feature should check behaviour, not the source text
  of generic_cancel_test.go, and the slow-shell case should run in a normal
  go test without an environment variable.

  Scenario: The env-var pid file delay hook is gone
    When the maintainer searches tracked files for "CLOCHE_TEST_PIDFILE_DELAY"
    Then no tracked file mentions it

  Scenario: The slow-shell case runs as a table-driven subtest in a normal go test
    When the maintainer runs the CancelKillsBackgroundChild test verbosely with no environment hook
    Then the run passes
    And the output shows one passing subtest with no delay and one with a 1s delay

  Scenario: The CancelKillsBackgroundChild test passes on twenty consecutive runs
    When the maintainer runs the CancelKillsBackgroundChild test 20 times with no environment hook
    Then the run passes

  Scenario: The deflake feature no longer greps test source or nests go test
    When the maintainer reads the cancel test deflake feature and its step definitions
    Then they do not read generic_cancel_test.go source text
    And they do not shell out to a nested go test

  Scenario: The duplicate cancel-kills-child scenario is removed from the deflake feature
    When the maintainer reads the cancel test deflake feature and its step definitions
    Then it has no scenario that cancels a step and checks the background child is gone
    And the generic adapter cancel feature still has that scenario
