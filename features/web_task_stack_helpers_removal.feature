Feature: Web task-stack helpers are covered by unit tests only
  The godog wrapper that ran `go test` on internal/adapters/web and grepped for
  subtest names asserted no product behaviour and duplicated the unit tests.
  It is removed; the unit tests stay.

  Scenario: The go-test-shelling wrapper files are gone
    Given the repository's tracked files
    Then no tracked file is the task-stack helpers feature or its step definitions in features

  Scenario: No feature scenario greps subprocess go test output for web subtests
    Given the repository's tracked feature step definitions
    Then none of them runs go test on the web adapter package and greps for PASS lines

  Scenario: Keeps working - the web helper unit tests are still tracked and defined
    Given the repository's tracked web adapter test files
    Then the task-stack helpers unit test file is tracked
    And it defines the tests for attempt number, display title, run repositories, repositories for run, run start time and current step start
