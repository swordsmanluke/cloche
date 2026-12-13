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

  Scenario: Forced shutdown with two busy host runs exits the daemon within the bound
    Given the daemon process is running with active host runs "w7t7" and "jgtk" each in a long-running step
    When the user runs "cloche shutdown --force"
    Then the daemon process exits within the shutdown bound
    And the daemon process did not need SIGKILL

  Scenario: SIGTERM stops host runs and orchestration loops the same way
    Given the daemon process is running with active host runs "w7t7" and "jgtk" each in a long-running step
    And an orchestration loop is running in the daemon process
    When the daemon process receives SIGTERM
    Then host runs "w7t7" and "jgtk" are cancelled
    And the orchestration loop starts no new runs
    And the daemon process exits within the shutdown bound
