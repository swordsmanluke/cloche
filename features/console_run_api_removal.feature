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
