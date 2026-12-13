Feature: Status page task titles link to the Task page
  On the Status page every row that has a task shows the task title as a link
  to /{project}/tasks/{task}, the same as the project Tasks tab.

  Scenario: A Running row title links to its Task page
    Given the project "alpha" has a running task "alpha-1" titled "Fix login"
    When the user opens the Status page
    Then the Running row titled "Fix login" links to "/alpha/tasks/alpha-1"

  Scenario: Project Tasks tab title links keep working
    Given the project "alpha" has a running task "alpha-1" titled "Fix login"
    When the user opens the "alpha" Tasks tab
    Then the Running row titled "Fix login" links to "/alpha/tasks/alpha-1"
