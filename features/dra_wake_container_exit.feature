Feature: A DRA wake ends when its container exits (wrapped_cloche-02m)
  When a DRA wake's agent container exits, the daemon must notice: the wake's
  step and run end failed within a minute, the run log shows the container's
  last output lines, the wake's egress sidecar and docker network are removed,
  and `cloche dra list` shows the DRA's last result as failed. The stopped agent
  container is kept for debugging. A daemon restart in the middle of a wake must
  not leave the DRA "running" or leak its egress sidecar and network.

  # L1: container exits before the agent is ready (fake runtime, exit code 97).

  Scenario: A wake whose container exits at once ends failed with the container's output
    Given a DRA "lantern-yard" whose wake container exits at once with code 97 and last line "lock-down: refusing to start agent"
    When the user runs "cloche dra wake lantern-yard"
    Then the wake run ends failed within a minute
    And the wake's run log contains "lock-down: refusing to start agent"
    And "cloche dra list" shows "lantern-yard" with last result "failed"

  Scenario: A wake whose container exits at once leaves no egress sidecar or network behind
    Given a DRA "lantern-yard" whose wake container exits at once with code 97 and last line "lock-down: refusing to start agent"
    When the user runs "cloche dra wake lantern-yard"
    Then the wake run ends failed within a minute
    And the wake's egress sidecar has been removed
    And the wake's docker network has been removed
    And the wake's stopped agent container is kept

  Scenario: A resuming wake whose containers exit at once also ends failed and cleans up
    Given a DRA "lantern-yard" with stored session "sess-old" whose wake containers all exit at once with code 97
    When the user runs "cloche dra wake lantern-yard"
    Then the wake run ends failed within a minute
    And no egress sidecar or docker network of that wake remains

  Scenario: After a wake whose container exited, the DRA can be woken again and its notes are untouched
    Given a DRA "lantern-yard" whose wake container exits at once with code 97 and last line "lock-down: refusing to start agent"
    And the DRA "lantern-yard" has host notes "newer host notes"
    When the user runs "cloche dra wake lantern-yard"
    And the wake run ends failed within a minute
    Then the DRA "lantern-yard" still has host notes "newer host notes"
    And running "cloche dra wake lantern-yard" again is accepted

  # L2: container exits while the agent is working on a step; exit 0 after a
  # delivered result is still a success. Checked against the real Docker runtime.

  Scenario: A container that exits non-zero mid-step ends the wake failed
    Given a DRA "lantern-yard" whose wake agent becomes ready and then its container exits with code 1 and last line "agent crashed" mid-step
    When the user runs "cloche dra wake lantern-yard"
    Then the wake run ends failed within a minute
    And the wake's run log contains "agent crashed"
    And the wake's egress sidecar has been removed
    And the wake's docker network has been removed
    And "cloche dra list" shows "lantern-yard" with last result "failed"

  Scenario: A container that exits cleanly after delivering its result is not a failure
    Given a DRA "lantern-yard" whose wake agent delivers result "success" and then its container exits with code 0
    When the user runs "cloche dra wake lantern-yard"
    Then the wake run ends succeeded
    And the wake's egress sidecar has been removed
    And the wake's docker network has been removed
    And "cloche dra list" shows "lantern-yard" with last result "succeeded"

  Scenario: With real Docker, a wake whose agent container exits at once leaves no egress resources
    Given Docker is available for DRA wake containers
    And a DRA "lantern-yard" whose real agent container exits at once with code 97
    When the user runs "cloche dra wake lantern-yard"
    Then the wake run ends failed within a minute
    And docker lists no egress container or network for the wake's run

  # L3: a daemon restart during a wake settles what it interrupted.

  Scenario: A daemon restart during a wake marks the DRA failed
    Given a DRA "lantern-yard" whose wake is running when the daemon stops
    When the daemon starts again
    Then "cloche dra list" shows "lantern-yard" with last result "failed"
    And running "cloche dra wake lantern-yard" again is accepted

  Scenario: A daemon restart removes the interrupted wake's egress sidecar and network
    Given a DRA "lantern-yard" whose wake is running when the daemon stops
    And the interrupted wake's agent container has stopped
    When the daemon starts again
    Then no egress sidecar or docker network of that wake remains
    And the wake's stopped agent container is kept

  Scenario: A daemon restart leaves egress resources of a still-running agent container alone
    Given a DRA egress sidecar and network whose agent container is still running
    When the daemon starts again
    Then that egress sidecar and network are still present
