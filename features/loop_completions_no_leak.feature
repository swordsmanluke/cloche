Feature: Loop completions channel does not leak goroutines after concurrency is raised
  The project page +/- controls can raise a loop's concurrency above the
  configured value. Stopping the loop afterwards must not strand run goroutines.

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
