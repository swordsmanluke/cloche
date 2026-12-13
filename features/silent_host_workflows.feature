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
