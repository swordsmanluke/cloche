Feature: A DRA wake ends when its agent container exits (wrapped_cloche-02m)
  When the agent container of a DRA wake exits, the daemon notices: the step and
  run end, the container's last output lines are in the run log, the run's egress
  sidecar and its docker network are removed, and the DRA's last result is
  updated. Previously a container that exited with code 97 left the run
  "running" for days, leaking one egress sidecar and one docker network per wake
  until new wakes could not get a network at all.

  # ── L1: container exits before the agent is ready (fake container runtime) ──

  Scenario: A wake whose container exits at once ends failed within a minute
    Given a DRA "games" whose agent container exits at once with code 97
    When the DRA is woken
    Then the wake's run ends as "failed" within 60 seconds
    And the wake's step ends as "fail"

  Scenario: The run log shows the container's last output
    Given a DRA "games" whose agent container prints "lock-down: refusing to start agent" and exits at once with code 97
    When the DRA is woken
    And the wake's run has ended
    Then "cloche logs" for the run contains "lock-down: refusing to start agent"

  Scenario: An early exit removes the egress sidecar and network but keeps the agent container
    Given a DRA "games" whose agent container exits at once with code 97
    When the DRA is woken
    And the wake's run has ended
    Then the run's egress sidecar has been removed
    And the run's docker network has been removed
    And the stopped agent container is kept for debugging

  Scenario: The DRA records the failure and accepts the next wake
    Given a DRA "games" whose agent container exits at once with code 97
    When the DRA is woken
    And the wake's run has ended
    Then "cloche dra list" shows the DRA's last result as "failed"
    And the DRA session file records last_result "failed"
    And a second wake of the DRA is accepted

  Scenario: Notes are not copied back from a container whose agent never started
    Given a DRA "games" whose agent container exits at once with code 97
    And the host copy of the DRA's "notes.md" contains "newer host notes"
    When the DRA is woken
    And the wake's run has ended
    Then the host copy of "notes.md" still contains "newer host notes"

  Scenario: A container that never becomes ready is torn down on the ready timeout
    Given a DRA "games" whose agent container stays up but never becomes ready
    When the DRA is woken
    And the agent ready timeout passes
    Then the wake's run ends as "failed"
    And the run's egress sidecar has been removed
    And the run's docker network has been removed

  Scenario Outline: Every end state of a wake removes the sidecar and the network
    Given a DRA "games" whose wake will end by "<ending>"
    When the DRA is woken
    And the wake's run has ended
    Then the run's egress sidecar has been removed
    And the run's docker network has been removed

    Examples:
      | ending                |
      | agent success         |
      | user cancel           |

  # ── L2: container exits during the agent; verified against real Docker ──

  Scenario: A container that exits mid-step ends the step as failed
    Given a DRA "games" whose agent is ready and working on a step
    When the agent container prints "agent crashed" and exits with code 1 before reporting a result
    Then the step ends as "fail" within 60 seconds
    And "cloche logs" for the run contains "agent crashed"
    And the run's egress sidecar has been removed
    And the run's docker network has been removed
    And "cloche dra list" shows the DRA's last result as "failed"

  Scenario: A mid-step exit is noticed even while the agent's connection stays open
    Given a DRA "games" whose agent is ready and working on a step
    And the agent's connection to the daemon is held open by the egress sidecar
    When the agent container exits with code 1 before reporting a result
    Then the step ends as "fail" within 60 seconds

  Scenario: A container that exits 0 after delivering its result is not a failure
    Given a DRA "games" whose agent is ready and working on a step
    When the agent reports the result "success" and its container exits with code 0
    Then the step ends as "success"
    And "cloche dra list" shows the DRA's last result as "succeeded"
    And the run's egress sidecar has been removed
    And the run's docker network has been removed

  @docker
  Scenario Outline: Against real Docker, an exiting container leaves no sidecar or network behind
    Given Docker is available
    And a DRA "games" whose agent container exits with code 97 "<when>"
    When the DRA is woken
    Then the wake's run ends as "failed" within 60 seconds
    And "docker ps -a" lists no egress container for the run
    And "docker network ls" lists no cloche-dra network for the run

    Examples:
      | when              |
      | at once           |
      | during a step     |

  # ── L3: a daemon restart during a wake (wrapped_cloche-02m L3) ──

  Scenario: A daemon restart during a wake marks the DRA's last result failed
    Given a DRA "games" whose session file records last_result "running" for a run the store holds as running
    When the daemon starts up
    Then the DRA session file records last_result "failed"
    And "cloche dra list" shows the DRA's last result as "failed"

  Scenario: A daemon restart removes the egress resources of interrupted wakes
    Given an egress sidecar and network left behind by a wake whose agent container has stopped
    When the daemon starts up
    Then the left-behind egress sidecar and network have been removed
    And the stopped agent container is still there
