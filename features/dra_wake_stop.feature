Feature: Stopping a DRA wake-up frees the DRA for its next wake
  After "cloche stop" on a running DRA wake-up, the daemon must stop treating
  that DRA as "already waking". Any terminal state of the wake run (cancelled,
  parked, failed, succeeded) frees the wake slot and updates the DRA's session
  record in dra-sessions.json. A stopped wake waits for the old container's
  teardown (including the notes.md copy-back) before a new wake may start, but
  only for a bounded time, so a hung teardown cannot block the DRA forever.

  Background:
    Given the daemon is running with a DRA "halcyon-rooms"

  Scenario: A new wake starts after the user stops a running wake
    Given a wake-up of "halcyon-rooms" is running with a stored session "sess-1"
    When the user runs "cloche stop" on that wake run
    And the user runs "cloche dra wake halcyon-rooms"
    Then a new wake-up of "halcyon-rooms" starts
    And the wake is not refused as "already running"

  Scenario: Stopping a resumed wake does not launch a fresh fallback session
    Given a wake-up of "halcyon-rooms" is running with a stored session "sess-1"
    When the user runs "cloche stop" on that wake run
    Then no fresh agent session is started for the stopped wake
    And the DRA's session record shows last result "cancelled", session "sess-1" and no last mode

  Scenario: Stopping a first wake (no stored session) frees the DRA
    Given a first wake-up of "halcyon-rooms" is running with no stored session
    When the user runs "cloche stop" on that wake run
    Then the DRA's session record shows last result "cancelled" with no session id
    And a new wake-up of "halcyon-rooms" can start

  Scenario: The heartbeat wakes the DRA again after a stopped wake
    Given a wake-up of "halcyon-rooms" is running with a stored session "sess-1"
    When the user runs "cloche stop" on that wake run
    And the DRA heartbeat fires
    Then a new wake-up of "halcyon-rooms" starts

  Scenario: A resume that fails on its own still falls back to a fresh session
    Given a wake-up of "halcyon-rooms" is running with a stored session "sess-1"
    When the resumed session fails without being stopped
    Then a fresh agent session is started for that wake
    And a new wake-up of "halcyon-rooms" can start once that wake ends

  Scenario Outline: Wakes that end on their own free the DRA and update its record
    Given a wake-up of "halcyon-rooms" is running with a stored session "sess-1"
    When the wake run ends as "<result>"
    Then the DRA's session record shows last result "<result>"
    And a new wake-up of "halcyon-rooms" can start

    Examples:
      | result    |
      | succeeded |
      | failed    |

  Scenario: A new wake waits for the stopped wake's teardown to finish
    Given a wake-up of "halcyon-rooms" is running whose container teardown hangs
    When the user runs "cloche stop" on that wake run
    And the user runs "cloche dra wake halcyon-rooms" while teardown is still running
    Then the new wake is refused as "already running"
    When the old container's teardown finishes, copying back its notes.md
    And the user runs "cloche dra wake halcyon-rooms"
    Then a new wake-up of "halcyon-rooms" starts

  Scenario: A hung teardown frees the DRA after a bounded wait
    Given the stopped-wake teardown timeout is 2 seconds
    And a wake-up of "halcyon-rooms" is running whose container teardown hangs
    When the user runs "cloche stop" on that wake run
    And the teardown timeout expires while teardown is still hung
    And the user runs "cloche dra wake halcyon-rooms"
    Then a new wake-up of "halcyon-rooms" starts
    And the DRA's session record shows last result "cancelled" for the stopped run

  Scenario: A late teardown from the stopped wake does not disturb the newer wake
    Given the stopped-wake teardown timeout is 2 seconds
    And a wake-up of "halcyon-rooms" is running whose container teardown hangs
    And the user stopped that wake and a newer wake-up of "halcyon-rooms" started after the timeout
    And the newer wake has written its own notes.md
    When the old wake's hung teardown finally finishes
    Then the newer wake still holds the DRA's wake slot
    And the DRA's session record still names the newer wake's run
    And the DRA's notes.md still holds the newer wake's notes
