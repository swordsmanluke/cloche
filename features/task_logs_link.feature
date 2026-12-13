Feature: A Logs link on every task view
  Wherever a task is shown (each task row on the Status page and the project
  Tasks tab, and the Task page header) a "Logs" link opens the Run page of the
  task's latest attempt, /{project}/tasks/{task}/runs/{run}. The Run page now
  has a Logs tab, so the link opens that tab (?tab=logs).

  Scenario: A Running row on the Status page has a Logs link
    Given project "alpha" has task "alpha-1" titled "Fix login" running as attempt "run-11"
    When the user opens the Status page for the Logs link check
    Then the Running row "Fix login" has a Logs link to "/alpha/tasks/alpha-1/runs/run-11?tab=logs"

  Scenario: A Needs attention row on the Status page has a Logs link
    Given project "alpha" has task "alpha-3" titled "Migrate db" needing attention after attempt "run-31"
    When the user opens the Status page for the Logs link check
    Then the Needs attention row "Migrate db" has a Logs link to "/alpha/tasks/alpha-3/runs/run-31?tab=logs"

  Scenario: A Recent row on the Status page has a Logs link
    Given project "alpha" has task "alpha-2" titled "Add search" finished as attempt "run-21"
    When the user opens the Status page for the Logs link check
    Then the Recent row "Add search" has a Logs link to "/alpha/tasks/alpha-2/runs/run-21?tab=logs"

  Scenario: Task rows on the project Tasks tab have a Logs link
    Given project "alpha" has a running, a needs-attention and a recent task, each with an attempt
    When the user opens the "alpha" Tasks tab for the Logs link check
    Then the Needs attention, Running and Recent rows each have a Logs link to their task's latest attempt

  Scenario: The Task page header has a Logs link
    Given project "alpha" has task "alpha-1" titled "Fix login" running as attempt "run-11"
    When the user opens the Task page "/alpha/tasks/alpha-1"
    Then the Task page header has a Logs link to "/alpha/tasks/alpha-1/runs/run-11?tab=logs"

  Scenario: The Logs link opens the latest attempt, not an earlier one
    Given project "alpha" has task "alpha-4" titled "Retry me" with attempts "run-41" then "run-42"
    When the user opens the Status page and the Task page "/alpha/tasks/alpha-4" for the Logs link check
    Then every Logs link for "Retry me" points at "run-42" and none at "run-41"

  Scenario: A task with no attempt shows no Logs link
    Given project "alpha" has task "alpha-5" titled "Not started" with no attempt
    When the user opens the Task page "/alpha/tasks/alpha-5"
    Then the page has no Logs link

  Scenario: The web dashboard docs describe the Logs link
    When the user reads docs/web-dashboard.md for the Logs link
    Then it says task rows and the Task page header have a Logs link to the latest attempt's Run page
