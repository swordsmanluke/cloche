Feature: StopRun does not ignore failed cancelled-marking writes
  Marking the run and attempt cancelled before stopping the container only
  works if those writes succeed, so failures must be logged and must keep the
  container running.

  Scenario: Stopping a run marks run and attempt cancelled before stopping the container
    Given a running run with an active attempt and a healthy store
    When the user stops the run
    Then the run and the attempt are marked cancelled
    And the container is stopped after those writes

  Scenario: A failing attempt write returns an error and leaves the container running
    Given a running run with an active attempt whose store fails SaveAttempt
    When the user stops the run
    Then StopRun returns an error
    And the container for the run is not stopped

  Scenario: A failing attempt write is logged
    Given a running run with an active attempt whose store fails SaveAttempt
    When the user stops the run
    Then the daemon log records the SaveAttempt failure

  Scenario: A failing run write is logged and returned
    Given a running run with an active attempt whose store fails UpdateRun
    When the user stops the run
    Then StopRun returns an error
    And the daemon log records the UpdateRun failure

  Scenario: A failing attempt lookup returns an error and leaves the container running
    Given a running run with an active attempt whose store fails GetAttempt
    When the user stops the run
    Then StopRun returns an error
    And the container for the run is not stopped

  Scenario: Task action notes follow the action key when Stop is in front of Release and Close
    Given a task with an active top-level run and a connected task provider
    When the task page actions are built for the task
    Then the actions are Stop, Run once, Release and Close in that order
    And the Release action and the Close action carry the explanatory notes
    And the Stop action carries neither note

  Scenario: Guard - task action notes still reach Release and Close when there is no Stop action
    Given a task with no active run and a connected task provider
    When the task page actions are built for the task
    Then the actions contain no Stop action
    And the Release action and the Close action carry the explanatory notes
