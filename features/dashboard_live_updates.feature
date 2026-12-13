Feature: Status page and project Tasks tab update live
  The Status page and a project's Tasks tab (/{project}) change by themselves as
  tasks start, change step, finish or get cancelled, without a browser reload.
  They build on the existing Tasks tab polling and the Status live endpoint.

  Scenario: A task that starts appears on the Status page without a reload
    Given the Status page is open in a browser with no task running
    When a task starts running
    Then the Running table shows a row for that task
    And the page was not reloaded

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
