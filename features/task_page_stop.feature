Feature: Stopping a task from the Task page
  The Stop button on the Task page (/{project}/tasks/{task}) does what Cancel
  does in the project Tasks table, and the daemon marks a run cancelled before
  it stops the container.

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
