Feature: A DRA wake whose container exits ends failed and leaves nothing behind (wrapped_cloche-02m)
  When the agent container of a DRA wake exits, before the agent is ready or
  while a step is pending, the wake ends as failed within a minute. The run
  log shows the container's last output lines, `cloche dra list` shows the
  DRA's last result as failed, and the wake's egress sidecar and docker
  network are removed. The stopped agent container is kept for debugging.
  A daemon restart during a wake settles that wake the same way on startup.

  # L1: container exits before the agent is ready (fake runtime, real pool,
  # executor, store and session file).

  Scenario: A wake whose container exits at once ends failed with its output in the run log
    Given a DRA "lantern-yard" whose agent container exits at once with code 97 printing "lock-down: refusing to start agent"
    When the user wakes "lantern-yard" with cloche dra wake
    Then the wake run ends as failed within a minute
    And the wake run's log contains "lock-down: refusing to start agent"
    And cloche dra list shows "lantern-yard" with last result "failed"
    And the wake's egress sidecar and docker network are removed
    And the wake's stopped agent container is kept

  Scenario: A DRA whose wake failed at container start can be woken again
    Given a DRA "lantern-yard" whose agent container exits at once with code 97 printing "lock-down: refusing to start agent"
    And a wake of "lantern-yard" has ended failed because its container exited
    When the user wakes "lantern-yard" with cloche dra wake
    Then the new wake of "lantern-yard" is accepted

  Scenario: A resume wake whose fresh fallback also exits at once leaks nothing
    Given a DRA "lantern-yard" with stored session "sess-old" whose agent containers all exit at once with code 97
    When the user wakes "lantern-yard" with cloche dra wake
    Then the wake run ends as failed within a minute
    And cloche dra list shows "lantern-yard" with last result "failed"
    And no egress sidecar or docker network of that wake remains

  Scenario: A wake whose agent never connects ends failed when the ready wait runs out
    Given a DRA "lantern-yard" whose agent container keeps running but never connects
    And the wait for a DRA agent to become ready is short
    When the user wakes "lantern-yard" with cloche dra wake
    Then the wake run ends as failed
    And cloche dra list shows "lantern-yard" with last result "failed"
    And the wake's egress sidecar and docker network are removed

  # L2: container exits after the agent is ready, and the Docker runtime is
  # verified for real (Docker-backed steps skip when Docker is unavailable).

  Scenario: A container that exits while a step is pending ends the wake failed
    Given a DRA "lantern-yard" whose agent becomes ready and then exits with code 1 printing "agent crashed mid-step" while its step is pending
    When the user wakes "lantern-yard" with cloche dra wake
    Then the wake run ends as failed within a minute
    And the wake run's log contains "agent crashed mid-step"
    And cloche dra list shows "lantern-yard" with last result "failed"
    And the wake's egress sidecar and docker network are removed

  Scenario: A container that exits cleanly after delivering its result still succeeds
    Given a DRA "lantern-yard" whose agent delivers result "success" and then its container exits with code 0
    When the user wakes "lantern-yard" with cloche dra wake
    Then the wake run ends as succeeded
    And cloche dra list shows "lantern-yard" with last result "succeeded"
    And the wake's egress sidecar and docker network are removed

  Scenario Outline: Under real Docker an exiting wake container leaves no egress container or network
    Given Docker is available for DRA wake container tests
    And a DRA "lantern-yard" in real Docker whose agent container exits <when> with code 97
    When the user wakes "lantern-yard" with cloche dra wake
    Then the wake run ends as failed within a minute
    And the wake run's log contains the container's last output lines
    And docker ps -a shows no egress container for the wake run
    And docker network ls shows no cloche-dra network for the wake run

    Examples:
      | when         |
      | at once      |
      | mid-step     |

  # L3: a daemon restart or crash during a wake is settled on startup.

  Scenario: A daemon restart during a wake marks the DRA's last result failed
    Given a wake of DRA "lantern-yard" is running in the daemon
    When the daemon stops abruptly and starts again
    Then cloche dra list shows "lantern-yard" with last result "failed"
    And the wake run is shown as failed by cloche status

  Scenario: A daemon restart during a wake removes the orphaned egress sidecar and network
    Given a wake of DRA "lantern-yard" is running in the daemon
    And the wake's agent container has stopped
    When the daemon stops abruptly and starts again
    Then the wake's egress sidecar and docker network are removed
    And the wake's stopped agent container is kept

  Scenario: A daemon restart leaves egress resources of a still-running container alone
    Given a DRA egress sidecar and network whose agent container is still running
    When the daemon stops abruptly and starts again
    Then that egress sidecar and network still exist
