Feature: Stopping a task from the Task page
  The Stop button on the Task page (/{project}/tasks/{task}) does what Cancel
  does in the project Tasks table, and the daemon marks a run cancelled before
  it stops the container.

  Scenario: Stop on the Task page cancels the running attempt
    Given task "wrapped_cloche-pn5a" has a running attempt "l0n3"
    When the user opens the Task page for "wrapped_cloche-pn5a" and presses Stop
    Then no error is shown on the page
    And attempt "l0n3" is cancelled
    And the attempt's container is stopped
    And attempt "l0n3" still has the final status cancelled once the container has stopped

  Scenario: Task page Stop and Tasks table Cancel have the same effect
    Given two tasks each have a running attempt
    When the user presses Stop on the Task page of one and Cancel in the Tasks table for the other
    Then both attempts end up cancelled
    And both tasks show the same status

  Scenario: Stop on the Task page uses the same request as Cancel in the table
    Given the Task page of a task with a running attempt is rendered
    Then its Stop button targets the same stop endpoint as the Tasks table Cancel button for that attempt

  Scenario: The daemon marks runs and attempt cancelled before stopping the container
    Given a run with an attempt is running in a container
    When the daemon handles a StopRun request for it
    Then the run and the attempt are recorded as cancelled before the container is stopped
    And the container is stopped and the run's context is cancelled afterwards

  Scenario: A workflow failure path sees the attempt as cancelled once its container stops
    Given a run with an attempt is running in a container
    When the daemon handles a StopRun request and the stopped container fails the workflow step
    Then the failure path observes the attempt as already cancelled with no waiting

  Scenario: Guard: stopping a run whose container is already gone still marks it cancelled
    Given a run with an attempt whose container no longer exists
    When the daemon handles a StopRun request for it
    Then the run and the attempt are recorded as cancelled

  Scenario: The web dashboard documentation describes Stop on the Task page
    Then docs/web-dashboard.md describes the Task page Stop button and what it does
