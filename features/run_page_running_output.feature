Feature: Run page shows step output while the attempt is running
  On the Run page, every step of an attempt that is still running shows its
  output: completed steps in full, the step in progress as far as it has got.
  Before this fix the output was usually blank until the attempt ended.

  Scenario: A completed container step of a running attempt shows its full output
    Given a running attempt whose container step "build" has completed with output "compiled 42 packages"
    When the user opens the run page of the running attempt
    And the user selects the "build" step on the run page
    Then the step detail Output shows "compiled 42 packages"

  Scenario: A completed host step of a running attempt shows its full output
    Given a running attempt whose host step "prepare" has completed with output "checked out main"
    When the user opens the run page of the running attempt
    And the user selects the "prepare" step on the run page
    Then the step detail Output shows "checked out main"

  Scenario: A completed step inside a called workflow shows its output
    Given a running attempt whose called workflow "develop" has a completed step "test" with output "ok 17 tests"
    When the user opens the run page of the running attempt
    And the user selects the "develop/test" step on the run page
    Then the step detail Output shows "ok 17 tests"

  Scenario: The step in progress shows the output produced so far
    Given a running attempt whose step "test" is in progress and has printed "running test 1 of 3"
    When the user opens the run page of the running attempt
    And the user selects the "test" step on the run page
    Then the step detail Output shows "running test 1 of 3"
    And the step detail Output is not blank

  Scenario: Output printed after the page was opened shows when the user reloads the run page
    Given a running attempt whose step "test" is in progress and has printed "running test 1 of 3"
    And the user has opened the run page of the running attempt
    When the step prints "running test 2 of 3"
    And the user reloads the run page
    And the user selects the "test" step on the run page
    Then the step detail Output shows "running test 1 of 3"
    And the step detail Output shows "running test 2 of 3"

  Scenario: A step with no output yet says so instead of staying blank
    Given a running attempt whose step "test" is in progress and has printed nothing
    When the user opens the run page of the running attempt
    And the user selects the "test" step on the run page
    Then the step detail Output says there is no output yet

  Scenario: Output of passed and failed attempts is still shown (guard)
    Given a finished attempt whose step "test" failed with output "FAIL: 2 tests"
    When the user opens the run page of the finished attempt
    And the user selects the "test" step on the run page
    Then the step detail Output shows "FAIL: 2 tests"

  Scenario: The dashboard documentation describes output on a running attempt
    When the maintainer reads docs/web-dashboard.md
    Then it says that a running attempt shows completed steps' output in full and the step in progress as far as it has got
