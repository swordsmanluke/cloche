Feature: Scoped Recent rows link to the right page for task-less runs
  On a project page the Recent list links each row to its detail page. A run
  that belongs to a task links to the task page; a run with no task links to
  the run page.

  Scenario: A run with a task links to the task page
    Given the project "alpha" has a recent run "run-1" for task "alpha-12"
    When I open the "/alpha" page
    Then the Recent row for that run links to "/alpha/tasks/alpha-12"

  Scenario: A task-less run links to the run page
    Given the project "alpha" has a recent run "run-2" with no task
    When I open the "/alpha" page
    Then the Recent row for that run links to "/alpha/runs/run-2"

  Scenario: Task and task-less runs are linked independently
    Given the project "alpha" has a recent run "run-1" for task "alpha-12"
    And the project "alpha" has a recent run "run-2" with no task
    When I open the "/alpha" page
    Then the Recent row for "run-1" links to "/alpha/tasks/alpha-12"
    And the Recent row for "run-2" links to "/alpha/runs/run-2"

  Scenario: Unscoped Recent rows are unaffected
    Given the project "alpha" has a recent run "run-2" with no task
    When I open the global status page
    Then the Recent row for that run does not link to "/alpha/run-2"
