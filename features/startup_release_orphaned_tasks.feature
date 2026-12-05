Feature: Daemon startup releases task claims of orphaned loop runs

  As a Cloche operator
  I want cloched to release the task claim of any loop run it fails on startup
  So that a daemon restart never leaves a task stuck in_progress with no run,
  invisible to the orchestration loop forever

  # ─── L1: startup sweep reports which tasks it will release ────────────────

  Scenario: An orphaned loop run's task is reported for release at startup
    Given project "/work/alpha" has a running auto run "r-100" claiming task "alpha-1"
    When cloched starts up after an unclean shutdown
    Then run "r-100" is failed with reason "daemon restarted while run was active"
    And the startup log contains "startup: releasing task alpha-1 (run r-100, project /work/alpha)"
    And task "alpha-1" is released exactly once

  Scenario: Every orphaned loop run across projects gets one release
    Given project "/work/alpha" has a running auto run "r-100" claiming task "alpha-1"
    And project "/work/beta" has a waiting auto run "r-200" claiming task "beta-7"
    When cloched starts up after an unclean shutdown
    Then task "alpha-1" is released exactly once
    And task "beta-7" is released exactly once

  Scenario: A parked run is left for the operator to review
    Given project "/work/alpha" has a parked auto run "r-300" claiming task "alpha-2"
    When cloched starts up after an unclean shutdown
    Then run "r-300" is still parked
    And task "alpha-2" is not released

  Scenario: A manually started run is failed but its task is not released
    Given project "/work/alpha" has a running manual run "r-400" claiming task "alpha-3"
    When cloched starts up after an unclean shutdown
    Then run "r-400" is failed with reason "daemon restarted while run was active"
    And task "alpha-3" is not released

  Scenario: An orphaned loop run with no task id is failed without a release
    Given project "/work/alpha" has a running auto run "r-500" with no task id
    When cloched starts up after an unclean shutdown
    Then run "r-500" is failed with reason "daemon restarted while run was active"
    And no task release is attempted

  Scenario: A second restart does not release the same task again
    Given project "/work/alpha" has a running auto run "r-100" claiming task "alpha-1"
    When cloched starts up after an unclean shutdown
    And cloched starts up after an unclean shutdown
    Then task "alpha-1" is released exactly once

  # ─── L2: the real release-task phase runs ─────────────────────────────────

  Scenario: Startup runs the project's release-task phase and the task returns to open
    Given project "/work/alpha" has a running auto run "r-100" claiming task "alpha-1"
    And task "alpha-1" is in_progress in the task tracker
    When cloched starts up after an unclean shutdown
    Then the "release-task" phase of project "/work/alpha" runs once for task "alpha-1"
    And task "alpha-1" is open in the task tracker

  Scenario: A failed release is logged and does not block other releases or startup
    Given project "/work/alpha" has a running auto run "r-100" claiming task "alpha-1"
    And project "/work/beta" has a running auto run "r-200" claiming task "beta-7"
    And the "release-task" phase of project "/work/alpha" fails
    When cloched starts up after an unclean shutdown
    Then the startup log contains a warning mentioning task "alpha-1"
    And the "release-task" phase of project "/work/beta" runs once for task "beta-7"
    And cloched finishes starting up

  Scenario: The next loop pass dispatches the released task again
    Given the orchestration loop for project "/work/alpha" is enabled
    And project "/work/alpha" has a running auto run "r-100" claiming task "alpha-1"
    When cloched starts up after an unclean shutdown
    And the orchestration loop runs its next pass
    Then a new run is dispatched for task "alpha-1"
