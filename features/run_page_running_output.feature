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
