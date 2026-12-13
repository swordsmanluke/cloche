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

  Scenario: System rows never appear on a project page
    Given the System project has a task needing attention
    When the user opens "/alpha"
    Then no System rows are shown

  Scenario: Task rows link to the Task page
    Given project "alpha" has a running task "alpha-1"
    When the user opens "/alpha"
    Then the row for "alpha-1" links to "/alpha/tasks/alpha-1"

  Scenario: Needs attention shows the same kinds and actions as Status
    Given project "alpha" has a task that failed 3 times
    When the user opens "/alpha"
    Then the Needs attention section shows a "Failed 3 times" row with its actions

  Scenario: Running section counts running and queued tasks
    Given project "alpha" has 2 running tasks and 1 queued task
    When the user opens "/alpha"
    Then the Running section lists the 2 running tasks and the queued task
    And the Tasks tab label shows a live count of 3

  Scenario: Tab count excludes finished tasks
    Given project "alpha" has 1 task needing attention and 5 finished tasks
    When the user opens "/alpha"
    Then the Tasks tab label shows a live count of 1

  Scenario: Needs attention is omitted when nothing needs attention
    Given project "alpha" has no tasks needing attention
    When the user opens "/alpha"
    Then there is no Needs attention section

  Scenario: Recent section lists finished tasks
    Given project "alpha" has finished tasks, some failed
    When the user opens "/alpha"
    Then the Recent section lists them with outcome, attempts and duration

  Scenario: Status page output is unchanged
    Given projects "alpha" and "beta" have tasks in every section
    When the user opens the Status page
    Then it shows the same sections and rows for all projects, including System, as before
