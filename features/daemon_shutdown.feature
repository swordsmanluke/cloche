Feature: Daemon shutdown stops host runs and exits within a bounded time (wrapped_cloche-aa6)
  "cloche shutdown" must treat host workflow runs as active work. Without
  --force it refuses while any run is active and names the runs; with --force
  it cancels them and reports which ones it cancelled. Once shutdown starts,
  no host run starts another step (no "connection refused" from steps that
  call back into a daemon that is gone), and the daemon process exits within
  a fixed bound, well under the 30s after which "make install" sends SIGKILL.
  SIGTERM/SIGINT take the same path as the shutdown command.

  # L1: the shutdown command's user-facing surface (refusal lists host runs,
  # --force cancels them and prints the cancelled run IDs).

  Scenario: Forced shutdown cancels active host runs and reports them
    Given the daemon is running with active host runs "w7t7" and "jgtk"
    When the user runs "cloche shutdown --force"
    Then the shutdown command succeeds
    And the shutdown output says it cancelled 2 runs, naming "w7t7" and "jgtk"
    And host runs "w7t7" and "jgtk" are cancelled

  Scenario: Shutdown without --force refuses while a host run is active
    Given the daemon is running with active host runs "jgtk"
    When the user runs "cloche shutdown"
    Then the shutdown command is refused
    And the refusal names the active run "jgtk"
    And host run "jgtk" is still running

  Scenario: The refusal names both host and container runs
    Given the daemon is running with active host runs "jgtk"
    And the daemon has an active container run "c9x2"
    When the user runs "cloche shutdown"
    Then the shutdown command is refused
    And the refusal names the active run "jgtk"
    And the refusal names the active run "c9x2"

  Scenario: Shutdown with no active runs reports nothing cancelled
    Given the daemon is running with no active runs
    When the user runs "cloche shutdown"
    Then the shutdown command succeeds
    And the shutdown output does not mention cancelled runs

  Scenario: Shutdown help explains what --force cancels
    When the user asks for help on "cloche shutdown"
    Then the help says --force cancels active host and container runs

  # L2: real bounded shutdown in cloched: host runs are cancelled and awaited,
  # no new step starts, the gRPC server stops with a timeout, the process exits.

  Scenario: Forced shutdown with two busy host runs exits the daemon within the bound
    Given the daemon process is running with active host runs "w7t7" and "jgtk" each in a long-running step
    When the user runs "cloche shutdown --force"
    Then the daemon process exits within the shutdown bound
    And the daemon process did not need SIGKILL

  Scenario: A cancelled host run does not start its next step
    Given the daemon process is running a host run "jgtk" whose current step is long-running and has a next step
    When the user runs "cloche shutdown --force"
    Then the current step of "jgtk" is cancelled
    And the next step of "jgtk" is never started
    And host run "jgtk" ends as cancelled or failed

  Scenario: No step calls back into a stopped daemon after shutdown starts
    Given the daemon process is running a host run "jgtk" whose next step runs "cloche get temp_file_dir"
    When the user runs "cloche shutdown --force" while the current step of "jgtk" is running
    And the daemon process has exited
    Then the daemon log has no "connection refused" errors from host steps

  Scenario: SIGTERM stops host runs and orchestration loops the same way
    Given the daemon process is running with active host runs "w7t7" and "jgtk" each in a long-running step
    And an orchestration loop is running in the daemon process
    When the daemon process receives SIGTERM
    Then host runs "w7t7" and "jgtk" are cancelled
    And the orchestration loop starts no new runs
    And the daemon process exits within the shutdown bound

  Scenario: A step that ignores cancellation does not hold the daemon past the bound
    Given the daemon process is running a host run "w7t7" whose step ignores cancellation
    When the user runs "cloche shutdown --force"
    Then the daemon process exits within the shutdown bound
    And the daemon process did not need SIGKILL
