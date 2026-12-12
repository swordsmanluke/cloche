Feature: The console-only run branch, diff, console and activity APIs are gone
  As an operator I no longer have the old console's per-run branch, diff and
  console JSON endpoints or the activity feed endpoint, while every page and
  API I still use works as before.

  Scenario: The run branch, diff and console addresses answer not found
    Given a pruned dashboard with a project "cloche" that has a finished run with a branch and a diff
    When these requests are made to the pruned dashboard:
      | method | address                    |
      | GET    | /api/runs/run-1/branch     |
      | GET    | /api/runs/run-1/diff       |
      | GET    | /api/runs/run-1/console    |
    Then every pruned dashboard request is answered with the JSON not-found response and no run data

  Scenario: The activity feed address answers not found
    Given a pruned dashboard with a project "cloche" that has recent activity
    When these requests are made to the pruned dashboard:
      | method | address       |
      | GET    | /api/activity |
    Then every pruned dashboard request is answered with the JSON not-found response and no run data

  Scenario: Every dashboard page still shows its runs and tasks
    Given a pruned dashboard with a project "cloche" that has a finished run with a branch and a diff
    When the operator visits the Status, Tasks, Task, Run and System pages of the pruned dashboard
    Then each pruned dashboard page shows its own content with no script errors
    And no pruned dashboard page asks the daemon for anything that is not found

  Scenario: Remaining run APIs keep working
    Given a pruned dashboard with a project "cloche" that has a finished run with a branch and a diff
    When the operator requests the remaining run and project APIs of the pruned dashboard
    Then each remaining pruned dashboard API answers successfully with its data

  Scenario: The dashboard documentation no longer lists the removed addresses
    Then the tracked document "docs/web-dashboard.md" mentions none of the run branch, diff, console or activity addresses
    And every address listed in that document is served by the pruned dashboard
