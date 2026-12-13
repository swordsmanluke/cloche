Feature: StopRun recovers from a failed attempt write and stops every run it can
  A failed attempt write must not leave the run marked cancelled with a live
  container, and one failing run must not stop the others from being stopped.

  Scenario: A failed attempt write leaves the run active
    Given a task run with a live container whose store fails the attempt write
    When the user stops the task
    Then the stop reports an error
    And the run is still in an active state
    And the container of the run has not been stopped

  Scenario: Retrying the stop with a healthy store stops the container
    Given a task run with a live container whose store fails the attempt write
    And the user stopped the task once and it failed
    When the store is healthy again and the user stops the task a second time
    Then the stop succeeds rather than reporting no active runs
    And the container of the run is stopped
    And the run and its attempt are marked cancelled

  Scenario: A failed attempt write on a host run still allows a later cancel
    Given a task host run with a cancel function whose store fails the attempt write
    When the user stops the task
    Then the stop reports an error
    And the run is still in an active state
    When the store is healthy again and the user stops the task a second time
    Then the host run cancel function has been called

  Scenario: One failing run does not prevent the other runs of the task from being stopped
    Given a task with three active runs where the store fails the attempt write for the second run only
    When the user stops the task
    Then the first and third runs are cancelled and their containers stopped
    And the second run is still in an active state
    And the stop reports an error naming the second run

  Scenario: Several failing runs are all reported
    Given a task with three active runs where the store fails the attempt write for every run
    When the user stops the task
    Then the stop error names all three runs
    And all three runs are still in an active state

  Scenario: The usage guide describes the stop behaviour on failure
    When the user reads the stop section of the usage guide
    Then it says a failed stop leaves the run active so the stop can be retried
    And it says the remaining runs of the task are still stopped and errors are reported at the end
