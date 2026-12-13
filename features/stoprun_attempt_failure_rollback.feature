Feature: StopRun recovers from a failed attempt write and stops every run it can
  A failed attempt write must not leave the run marked cancelled with a live
  container, and one failing run must not stop the others from being stopped.

  Scenario: A failed attempt write on a host run still allows a later cancel
    Given a task host run with a cancel function whose store fails the attempt write
    When the user stops the task
    Then the stop reports an error
    And the run is still in an active state
    When the store is healthy again and the user stops the task a second time
    Then the host run cancel function has been called
