Feature: Status page and project Tasks tab update live
  The Status page and a project's Tasks tab (/{project}) change by themselves as
  tasks start, change step, finish or get cancelled, without a browser reload.
  They build on the existing Tasks tab polling and the Status live endpoint.

  Scenario: A task that starts appears on the Status page without a reload
    Given the Status page is open in a browser with no task running
    When a task starts running
    Then the Running table shows a row for that task
    And the page was not reloaded

  Scenario: A task that changes step is updated in place on the Status page
    Given the Status page is open showing a running task on step "implement"
    And the user has scrolled down and focused a link in another row
    When the task moves to step "review"
    Then the task's row shows step "review"
    And the scroll position and the focused element are unchanged

  Scenario: A finished task moves from Running to Recent
    Given the Status page is open showing a running task
    When the task finishes
    Then the task is no longer in the Running table
    And the task appears in the Recent list

  Scenario: A cancelled task leaves Running on the Status page
    Given the Status page is open showing a running task
    When the task is cancelled
    Then the task is no longer in the Running table

  Scenario: A task needing attention appears in Needs attention live
    Given the Status page is open with an empty Needs attention section
    When a task fails and needs attention
    Then the Needs attention section lists that task

  Scenario: The project Tasks tab updates its rows and queued list live
    Given a project's Tasks tab is open showing a queued task and a running task
    When the queued task starts and the running task finishes
    Then the queued list no longer shows the started task
    And the Running section shows the started task
    And the finished task is shown under Recent
    And the page was not reloaded

  Scenario: Elapsed times keep ticking between updates
    Given the Status page is open showing a running task with elapsed time "2m 00s"
    When 5 seconds pass with no change on the server
    Then the task's elapsed time has advanced by about 5 seconds

  Scenario: Updates stop while the tab is hidden and resume when it is shown
    Given the Status page is open and receiving live updates
    When the browser tab becomes hidden
    Then the page makes no further polling requests and holds no open stream
    When the browser tab becomes visible again
    Then the page fetches the current state and live updates resume

  Scenario: The Tasks tab and Status page share one live mechanism
    Given the dashboard's static scripts and handlers
    When the live update code for both pages is inspected
    Then the Tasks tab reuses the existing project-tasks polling and the Status live endpoint
    And no third update mechanism is added

  Scenario: The dashboard documentation describes live updates
    Given docs/web-dashboard.md
    When a reader looks for how the Status page and Tasks tab refresh
    Then it says both update live, pause while the tab is hidden, and need no manual reload
