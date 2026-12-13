Feature: Engine status tests do not depend on the wall clock
  The engine status handler tests seed finished runs minutes before the fake
  clock and assert how many finished "today". When they ran shortly after
  00:00 UTC those runs fell on the previous day and the tests (and the
  windows_vet_clean engine-status scenario) failed.

  Scenario: Every engine status test world starts on a pinned mid-day clock
    Given the engine status test file internal/adapters/web/handler_engine_status_test.go
    When its tracked source is searched for wall-clock reads
    Then the only wall-clock read is the helper that builds a mid-day time for today
    And the default clock of a new engine world is that mid-day time

  Scenario: Seeded fixtures stay inside today whatever the real time of day
    Given the engine status test file internal/adapters/web/handler_engine_status_test.go
    When the pinned clock is evaluated at 00:15 UTC
    Then runs seeded 30 minutes before the clock still fall on the same day as the clock

  Scenario: Engine status tests still pass (guard)
    Given the engine status test file internal/adapters/web/handler_engine_status_test.go
    When the engine status tests are run
    Then the engine status tests pass
