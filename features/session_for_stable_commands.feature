Feature: Container session docker commands are deterministic
  Starting a container session issues the same docker commands in the same
  order every time, regardless of how goroutines are scheduled and regardless
  of whether start-up timing is being recorded. The bug being fixed is a flaky
  test: the recorded docker commands sometimes lacked 'inspect' and 'logs'.

  # L1 reproduces the flake deterministically and names the root cause.
  # L2 fixes it and proves stability; production docker commands are unchanged.

  Scenario: Repeated session starts record identical docker commands
    Given a container pool running on the fake docker
    When a session is started 50 times in a row
    Then every run recorded the same docker commands
    And every run's commands include "inspect" and "logs"

  Scenario: Timing recording does not change the docker commands
    Given a container pool running on the fake docker
    When a session is started once with timing recording and once without
    Then both starts recorded identical docker commands

  Scenario: The agent-ready notification arriving early does not drop commands
    Given a container pool running on the fake docker
    And the agent-ready notification is delivered before the session is requested
    When a session is requested
    Then the recorded docker commands include "inspect" and "logs"

  Scenario: The agent-ready notification arriving late does not drop commands
    Given a container pool running on the fake docker
    And the agent-ready notification is delivered after the session is requested
    When a session is requested
    Then the recorded docker commands include "inspect" and "logs"

  Scenario: The previous flake can be reproduced on demand
    Given the flaky ordering is forced by a deterministic hook
    When the session-commands check runs against the unfixed ordering
    Then the check fails because "inspect" and "logs" are missing

  Scenario: The root cause is documented
    Given the reproduction has run
    Then the bead notes name the exact racing goroutines
    And the notes state whether the bug is in the test or in the pool

  Scenario: The check passes under the race detector 500 times
    Given the fix is applied
    When the session-commands check runs 500 times with the race detector
    Then every run passes

  Scenario: The whole docker package stays green across repeated runs
    Given the fix is applied
    When the full docker package test suite runs repeatedly
    Then every run passes

  Scenario: Production docker commands are unchanged by the fix
    Given the fix is applied
    When a session is started on the fake docker
    Then the recorded docker commands match those issued before the fix
