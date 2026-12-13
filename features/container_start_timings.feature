Feature: Per-phase container start-up timings in run metrics
  Every container start records how long each start-up phase took, so that
  slow starts can be diagnosed and the design's estimates replaced by
  measurements. Phases, in order: snapshot, freshness, egress, create, copy,
  overrides/auth, start, running check, AgentReady. Timing is observational
  only and never changes what is copied, mounted, or isolated.

  # L1 (surface, fake timings) renders; L2 (real Docker start path) records.

  Scenario: Timings are recorded by a real start and persisted with the run
    Given a run whose container is started through the Docker start path
    When the run finishes and the user later views its metrics
    Then the phase durations shown come from the recorded start, not placeholder data

  Scenario: Recorded phases are timed in the order they actually ran
    Given a run whose container is started with a controlled clock
    When the start completes
    Then each phase's duration equals the time that phase took on the controlled clock
    And the recorded phases are in start-up order

  Scenario: A start that fails midway still records the phases it reached
    Given a run whose container start fails during the seed phase
    When the user views the run's metrics
    Then the phases up to and including "seed" are shown with durations
    And the phases after "seed" are not shown
