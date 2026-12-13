Feature: Project-scoped task sections on the project Tasks tab
  The project page at /{project} shows the Status page's Needs attention,
  Running and Recent sections for that one project only.

  Background:
    Given a daemon with projects "alpha" and "beta" and the System pseudo-project

  Scenario: Project page lists only that project's tasks
    Given project "alpha" has a failed task, a running task and a finished task
    And project "beta" has a failed task, a running task and a finished task
    When the user opens "/alpha"
    Then the Needs attention, Running and Recent sections list only alpha's tasks

  Scenario: Running section counts running and queued tasks
    Given project "alpha" has 2 running tasks and 1 queued task
    When the user opens "/alpha"
    Then the Running section lists the 2 running tasks and the queued task
    And the Tasks tab label shows a live count of 3
