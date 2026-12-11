Feature: Silent host workflows leave no run history (wrapped_cloche-xa0)
  The list-tasks workflow is polled by the orchestration loop and is meant to
  be silent. A successful poll must write nothing to the run history; a failed
  poll stays visible; rows already written by past polls can be purged.

  Scenario: A successful list-tasks poll writes no run history
    Given a project with an empty run history
    When the orchestration loop polls list-tasks and it succeeds
    Then no runs, steps, logs, attention items or usage rows were added

  Scenario: Tasks are still dispatched from a silent poll
    Given a project with an empty run history
    And list-tasks reports the ready task "task-1"
    When the orchestration loop polls list-tasks and it succeeds
    Then the loop dispatches "task-1"
    And no runs, steps, logs, attention items or usage rows were added

  Scenario: Many successful polls leave the history flat
    Given a project with an empty run history
    When the orchestration loop polls list-tasks and it succeeds 100 times
    Then the row count of every run-history table is unchanged

  Scenario: A failed list-tasks poll stays visible
    Given a project with an empty run history
    When the orchestration loop polls list-tasks and it fails
    Then the run history shows a failed list-tasks run
    And that run keeps its step logs

  Scenario: A failure after silent successes still shows only the failure
    Given a project with an empty run history
    When the orchestration loop polls list-tasks and it succeeds 5 times
    And the orchestration loop polls list-tasks and it fails
    Then the run history contains exactly 1 list-tasks run

  Scenario: Ordinary workflow runs are still recorded
    Given a project with an empty run history
    When a user runs a normal workflow that succeeds
    Then the run history shows that run with its steps and logs

  Scenario: Other loop-internal workflows are recorded once per event, not per poll
    Given a project with an empty run history
    When the loop runs claim-task and release-task once each
    Then each of them is recorded as exactly 1 run

  Scenario: Cleanup purges existing list-tasks runs and their child rows
    Given a run history holding 50 successful list-tasks runs and 3 runs of other workflows
    When the one-off list-tasks cleanup runs
    Then no list-tasks runs remain
    And no step, log, attention or usage rows are orphaned
    And the 3 runs of other workflows are untouched

  Scenario: Running the cleanup twice changes nothing the second time
    Given a run history holding 50 successful list-tasks runs and 3 runs of other workflows
    When the one-off list-tasks cleanup runs
    And the one-off list-tasks cleanup runs again
    Then the second run deletes no rows

  Scenario: Cleanup reclaims disk space
    Given a run history holding 500 successful list-tasks runs and 3 runs of other workflows
    And the database file size is recorded
    When the one-off list-tasks cleanup runs
    Then the database file is smaller than before
