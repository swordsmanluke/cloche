Feature: Daemon startup releases task claims of orphaned loop runs

  As a Cloche operator
  I want cloched to release the task claim of any loop run it fails on startup
  So that a daemon restart never leaves a task stuck in_progress with no run,
  invisible to the orchestration loop forever

  # ─── L1: startup sweep reports which tasks it will release ────────────────

  Scenario: Startup runs the project's release-task phase and the task returns to open
    Given project "/work/alpha" has a running auto run "r-100" claiming task "alpha-1"
    And task "alpha-1" is in_progress in the task tracker
    When cloched starts up after an unclean shutdown
    Then the "release-task" phase of project "/work/alpha" runs once for task "alpha-1"
    And task "alpha-1" is open in the task tracker
