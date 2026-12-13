Feature: Loop completions channel does not leak goroutines after concurrency is raised
  The project page +/- controls can raise a loop's concurrency above the
  configured value. Stopping the loop afterwards must not strand run goroutines.

  Scenario: Stopping a loop whose cap was raised at runtime lets every run goroutine exit
    Given a loop configured with a maximum concurrency of 2
    And the concurrency is raised to 6 at runtime
    And 6 runs are in flight
    When the loop is stopped and all 6 runs finish
    Then every run goroutine has exited

  Scenario: Hitting the consecutive-failure limit with a raised cap leaves no goroutines behind
    Given a loop configured with a maximum concurrency of 1 and a consecutive-failure limit
    And the concurrency is raised to 5 at runtime
    And 5 runs are in flight
    When all 5 runs fail and the loop stops
    Then every run goroutine has exited

  Scenario: Stop on error with a raised cap leaves no goroutines behind
    Given a loop configured with a maximum concurrency of 1 and stop on error enabled
    And the concurrency is raised to 4 at runtime
    And 4 runs are in flight
    When one run fails and the others finish
    Then every run goroutine has exited

  Scenario: Slot history reports the runtime concurrency cap
    Given a loop configured with a maximum concurrency of 2
    And the concurrency is raised to 6 at runtime
    When the slot history is read
    Then it reports 6 slots rather than 2

  Scenario: The loop log reports the runtime concurrency cap
    Given a loop configured with a maximum concurrency of 2
    And the concurrency is raised to 6 at runtime
    When the loop starts a scan and logs its concurrency
    Then the log line shows a maximum of 6 rather than 2
