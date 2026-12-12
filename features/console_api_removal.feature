Feature: The console-only task stack and task attempts APIs are gone
  As an operator I no longer have the old console's task-stack and per-task
  attempts JSON endpoints, while every page and API I still use works as before.

  Scenario: The task stack and task attempts addresses answer not found
    Given a trimmed dashboard with a project "cloche" that has tasks with several attempts
    When these requests are made to the trimmed dashboard:
      | method | address                                    |
      | GET    | /api/projects/cloche/tasks/stack           |
      | GET    | /api/projects/cloche/tasks/T-1/attempts    |
    Then every trimmed dashboard request is answered with the JSON not-found response and no task data

  Scenario: Every dashboard page still shows its tasks and attempts
    Given a trimmed dashboard with a project "cloche" that has tasks with several attempts
    When the operator visits the Status, Tasks, Task, Run and System pages of the trimmed dashboard
    Then each trimmed dashboard page shows its tasks, attempts, titles and start times
    And no trimmed dashboard page asks the daemon for anything that is not found

  Scenario: The dashboard documentation no longer lists the removed addresses
    Then the tracked document "docs/web-dashboard.md" mentions neither the task stack nor the task attempts address
    And every address listed in that document is served by the trimmed dashboard
