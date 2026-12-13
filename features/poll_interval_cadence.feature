Feature: Poll steps fire at their configured interval
  A poll step declared with interval = "30s" must run its poll script about
  every 30 seconds, regardless of how often the orchestration loop ticks.
  Intervals that cannot be honoured are rejected or warned about by the
  validator instead of being silently stretched.

  # L1 = validator floor + cadence test (fake clock, stubbed poll runner)
  # L2 = polls driven from their own timer in the poll coordinator

  Scenario: Two polls with different intervals keep independent cadences
    Given a poll step "fast" with interval "30s" and a poll step "slow" with interval "90s"
    When 6 minutes of fake time pass
    Then "fast" ran about every 30 seconds
    And "slow" ran about every 90 seconds

  Scenario: Poll timeout is still honoured
    Given a poll step with interval "30s" and timeout "2m"
    And the poll script never reports ready
    When 5 minutes of fake time pass
    Then the step ends as timed out after about 2 minutes
    And the poll script is not run again after the timeout

  Scenario: A slow poll script does not cause overlapping runs
    Given a poll step with interval "30s" and timeout "24h"
    And each poll script run takes 45 seconds
    When 5 minutes of fake time pass
    Then no two runs of the poll script overlap

  Scenario: A standalone poll step honours its interval too
    Given a standalone poll step with interval "30s" and timeout "24h"
    When 5 minutes of fake time pass
    Then the poll script ran about every 30 seconds
