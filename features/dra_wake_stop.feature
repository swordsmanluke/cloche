Feature: Stopping a DRA wake-up frees the DRA for a new wake (wrapped_cloche-gx5)
  After "cloche stop" on a running DRA wake-up, the daemon must no longer refuse
  a new wake of that DRA with "a wake-up of this DRA is already running". Any
  terminal state of the wake run (cancelled, failed, succeeded) frees the DRA
  and updates its record in dra-sessions.json. No daemon restart is needed.

  # L1: stop ends the wake (no fallback 'fresh' agent), slot freed, record updated.

  Scenario: Stopping a wake that resumes a stored session lets a new wake start
    Given a DRA "halcyon-rooms" with a stored session "sess-old"
    And a wake of "halcyon-rooms" is running and its resume agent is busy
    When the user runs cloche stop on the wake run
    Then no fresh agent is started for the stopped wake
    And the stopped wake's session record shows last result "cancelled" with session "sess-old"
    And running "cloche dra wake halcyon-rooms" starts a new wake

  Scenario: Stopping the first wake of a DRA lets a new wake start
    Given a DRA "halcyon-rooms" with no stored session
    And a wake of "halcyon-rooms" is running and its agent is busy
    When the user runs cloche stop on the wake run
    Then the stopped wake's session record shows last result "cancelled"
    And running "cloche dra wake halcyon-rooms" starts a new wake

  Scenario: The heartbeat may wake a DRA again after its wake was stopped
    Given a DRA "halcyon-rooms" with a stored session "sess-old"
    And a wake of "halcyon-rooms" is running and its resume agent is busy
    When the user runs cloche stop on the wake run
    And the DRA heartbeat fires for "halcyon-rooms"
    Then the heartbeat starts a new wake of "halcyon-rooms"

  Scenario: A resume that fails on its own still falls back to a fresh session
    Given a DRA "halcyon-rooms" with a stored session "sess-old"
    When a wake of "halcyon-rooms" runs and its resume agent fails without being stopped
    Then a fresh agent is started for that wake
    And after the wake ends a new wake of "halcyon-rooms" can start

  Scenario Outline: A wake that ends on its own frees the DRA and updates its record
    Given a DRA "halcyon-rooms" with a stored session "sess-old"
    When a wake of "halcyon-rooms" runs and ends with result "<result>"
    Then the wake's session record shows last result "<result>"
    And running "cloche dra wake halcyon-rooms" starts a new wake

    Examples:
      | result    |
      | succeeded |
      | failed    |

  # L2: a stopped wake holds the DRA until its container's teardown (including
  # the notes.md copy-back) ends, or a bounded wait for it runs out (ruling
  # CLOCHE-Q183). A late teardown never touches a newer wake.

  Scenario: A stopped wake holds the DRA until its container's teardown ends
    Given a DRA "halcyon-rooms" with a stored session "sess-old"
    And a wake of "halcyon-rooms" is running and its resume agent is busy
    And stopping that wake's container hangs
    When the user runs cloche stop on the wake run
    Then a further wake of "halcyon-rooms" is still refused as already running
    When the hung container stop of the old wake completes
    Then the stopped wake's session record shows last result "cancelled" with session "sess-old"
    And the DRA's notes are the ones the stopped wake copied out
    And running "cloche dra wake halcyon-rooms" starts a new wake

  Scenario: A hung teardown holds the DRA only for a bounded wait
    Given a DRA "halcyon-rooms" with a stored session "sess-old"
    And a wake of "halcyon-rooms" is running and its resume agent is busy
    And stopping that wake's container hangs
    And the wait for a stopped wake's teardown is short
    When the user runs cloche stop on the wake run
    Then a further wake of "halcyon-rooms" is still refused as already running
    When the wait for the stopped wake's teardown runs out
    Then the stopped wake's session record shows last result "cancelled" with session "sess-old"
    And running "cloche dra wake halcyon-rooms" starts a new wake

  Scenario: The stopped wake's late teardown does not disturb the newer wake
    Given a DRA "halcyon-rooms" with a stored session "sess-old"
    And a wake of "halcyon-rooms" is running and its resume agent is busy
    And stopping that wake's container hangs
    And the wait for a stopped wake's teardown is short
    And the user has run cloche stop on the wake run
    And a new wake of "halcyon-rooms" is running
    When the hung container stop of the old wake completes
    Then a further wake of "halcyon-rooms" is still refused as already running
    And the session record names the new wake's run
    And the DRA's notes are not overwritten by the old wake's copy-out
