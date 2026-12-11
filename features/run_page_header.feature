Feature: Run page header and attempts comparison
  The top half of a run page tells the user, in plain words, what happened on
  this attempt and how it compares with earlier attempts at the same task.

  Scenario: A failed run shows header, outcome banner and facts
    Given a task with three failed attempts that each stopped at "develop > test"
    When the user opens the run page for attempt 3
    Then the breadcrumb ends with "Attempt 3"
    And the page shows the task title and its actions
    And the outcome banner shows a "Failed" pill and a sentence naming the stopped step "develop > test"
    And the facts row shows workflow, run id, started, duration, tokens with agent, container and base revision

  Scenario: The attempts table lists every attempt for the task
    Given a task with three failed attempts that each stopped at "develop > test"
    When the user opens the run page for attempt 3
    Then the attempts table has columns Attempt, Stopped at, First error, Duration, Tokens and Prompt used
    And the attempts table has three rows, each showing its run id
    And each row shows the stopped step beside a result pill

  Scenario: The attempt being viewed is highlighted
    Given a task with three failed attempts that each stopped at "develop > test"
    When the user opens the run page for attempt 2
    Then only the row for attempt 2 is highlighted as selected

  Scenario: Repeated identical first errors are obvious
    Given a task with three failed attempts that each stopped at "develop > test"
    And all three attempts failed with the same first error line
    When the user opens the run page for attempt 3
    Then the first error line appears in monospace on all three rows
    And its text matches the first error line of the failing step's output

  Scenario: The prompt used is shown as file at revision
    Given a task whose attempts ran with prompt "implement.md" at revision "e0ad5d4"
    When the user opens the run page for the latest attempt
    Then the Prompt used cell reads "implement.md @ e0ad5d4"

  Scenario: A successful run shows a success banner
    Given a task with a single successful attempt
    When the user opens the run page for attempt 1
    Then the outcome banner shows a success pill and no stopped-at step
    And the attempts table has one row, highlighted as selected

  Scenario: Missing data shows a placeholder instead of an error
    Given a run whose container size and prompt revision are not recorded
    When the user opens the run page
    Then the page loads without an error
    And the container size and the prompt revision show "unknown"

  Scenario: A run still in progress is described as running
    Given a task with two attempts where the second is still running
    When the user opens the run page for attempt 2
    Then the outcome banner says the run is still running
    And the attempts table shows both attempts with attempt 2 highlighted

  Scenario: The page fits a phone-width screen
    Given a task with three failed attempts that each stopped at "develop > test"
    When the user opens the run page at a 375px wide screen
    Then the page does not scroll horizontally
    And the attempts table scrolls inside its own panel
