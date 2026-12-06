Feature: Per-phase container start-up timings in run metrics
  Every container start records how long each start-up phase took, so that
  slow starts can be diagnosed and the design's estimates replaced by
  measurements. Phases, in order: snapshot, freshness, egress, create, copy,
  overrides/auth, start, running check, AgentReady. Timing is observational
  only and never changes what is copied, mounted, or isolated.

  # L1 (surface, fake timings) renders; L2 (real Docker start path) records.

  Scenario: A normal start shows its phase table in the run metrics
    Given a finished run whose container started normally
    When the user views the run's metrics
    Then a "container start-up" section lists one start
    And the start is labelled as a normal start
    And the phases appear in order: snapshot, freshness, create, copy, overrides/auth, start, running check, AgentReady
    And every phase shows a duration

  Scenario: A normal start has no egress phase
    Given a finished run whose container started normally
    When the user views the run's metrics
    Then the start-up section has no "egress" phase

  Scenario: A locked DRA start includes the egress phase
    Given a finished run whose container started in locked DRA mode
    When the user views the run's metrics
    Then the start is labelled as a locked start
    And the "egress" phase appears after "freshness" and before "create"
    And every phase shows a duration

  Scenario: Each container start in a run gets its own record
    Given a finished run that started two containers
    When the user views the run's metrics
    Then the "container start-up" section lists two separate starts

  Scenario: Runs without timings render cleanly
    Given a finished run recorded before start-up timings existed
    When the user views the run's metrics
    Then no "container start-up" section is shown
    And the metrics view succeeds without error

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
    Given a run whose container start fails during the copy phase
    When the user views the run's metrics
    Then the phases up to and including "copy" are shown with durations
    And the phases after "copy" are not shown

  Scenario: Recording timings does not change container isolation
    Given a run whose container is started with timing recording enabled
    When the start completes
    Then the copied files, mounts and locked settle window are identical to a start without timing
