Feature: Status page task titles link to the Task page
  On the Status page every row that has a task shows the task title as a link
  to /{project}/tasks/{task}, the same as the project Tasks tab.

  Scenario: A Running row title links to its Task page
    Given the project "alpha" has a running task "alpha-1" titled "Fix login"
    When the user opens the Status page
    Then the Running row titled "Fix login" links to "/alpha/tasks/alpha-1"

  Scenario: A Recent row with a task links its title to the Task page
    Given the project "alpha" has a finished run for task "alpha-2" titled "Add search"
    When the user opens the Status page
    Then the Recent row titled "Add search" links to "/alpha/tasks/alpha-2"

  Scenario: A Needs attention row title links to its Task page
    Given the project "alpha" has a failed task "alpha-3" titled "Migrate db" needing attention
    When the user opens the Status page
    Then the Needs attention row titled "Migrate db" links to "/alpha/tasks/alpha-3"

  Scenario: A Recent row for a run with no task does not link to a Task page
    Given the project "alpha" has a finished run with no task
    When the user opens the Status page
    Then the Recent row for that run has no link to a "/tasks/" page

  Scenario: Status page links match the project Tasks tab
    Given the project "alpha" has a running task "alpha-1" titled "Fix login"
    When the user opens the Status page and the "alpha" Tasks tab
    Then both pages link "Fix login" to the same Task page URL

  Scenario: Project Tasks tab title links keep working
    Given the project "alpha" has a running task "alpha-1" titled "Fix login"
    When the user opens the "alpha" Tasks tab
    Then the Running row titled "Fix login" links to "/alpha/tasks/alpha-1"

  Scenario: The web dashboard docs describe Status page title links
    When the user reads docs/web-dashboard.md
    Then it says Status page task titles link to the Task page
