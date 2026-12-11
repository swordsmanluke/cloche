Feature: Status page Running table and queued rows
  The Status page (/) shows what is running right now as a table under the
  heading "Running N of M slots", with queued runs listed below it. Each running
  row shows the task, workflow, step progress, current step, time in step,
  attempt, tokens and a Cancel button.

  Scenario: The Running table lists every running run with its details
    Given 5 runs are running and 1 run is queued, one of the running runs on a retry
    When the user opens the Status page
    Then the heading reads "Running 5 of 5 slots"
    And each running row shows the task title, "id · project", workflow, current step, time in step and tokens
    And each running row has a Cancel button

  Scenario: Progress is readable without colour
    Given a running run on step 3 of 6
    When the user opens the Status page
    Then its progress is an image labelled "Step 3 of 6"
    And its segments are marked done, current and todo in the page itself, not by colour alone

  Scenario: A failed step shows in the progress segments
    Given a running run whose earlier step failed and was retried within the run
    When the user opens the Status page
    Then the failed segment is distinguishable from the done segments by label as well as colour

  Scenario: A first attempt is labelled as such
    Given a running run on its first attempt
    When the user opens the Status page
    Then its attempt pill reads "First attempt"

  Scenario: A retry shows its attempt number
    Given a running run on attempt 2
    When the user opens the Status page
    Then its attempt pill reads "Retry · attempt 2"

  Scenario: Queued runs appear below the table with their wait
    Given a run that has waited 3 minutes for a slot
    When the user opens the Status page
    Then below the Running table a row shows the pill "Queued 1"
    And the row reads "id · project · waiting 3m for a slot"
    And the row has a Cancel button

  Scenario: Cancel names the target and cancels only after confirmation
    Given a running run for task "weaver-pd2"
    When the user presses Cancel on that run
    Then a confirmation names "weaver-pd2"
    And confirming cancels that run and no other
    And dismissing the confirmation leaves the run running

  Scenario: Cancelling a queued run removes it from the queue
    Given a queued run for task "user-hecd"
    When the user cancels it and confirms
    Then the Status page no longer lists it as queued

  Scenario: With nothing running or queued the page offers a next action
    Given no runs are running and none are queued
    When the user opens the Status page
    Then the heading reads "Running 0 of 5 slots"
    And an empty state with a next action is shown instead of the table

  Scenario: The table scrolls inside its panel on narrow screens
    Given 5 runs are running
    When the user views the Status page at widths from 375px to 1440px
    Then the page itself never scrolls horizontally
    And the Running table scrolls inside its panel when it is too wide

  Scenario: Controls are reachable by keyboard
    Given 5 runs are running and 1 run is queued
    When the user tabs through the Status page
    Then the progress segments, attempt pills and Cancel buttons each take focus with a visible focus indicator
