Feature: Logs tab SSE replay dedupes by position, not by timestamp
  The log stream replays the whole log from its first line on every
  connection. The Logs tab must tell lines it already shows from new ones by
  their position in the log, so a line before the loaded window that happens
  to share the window's first timestamp and content is not mistaken for a
  window line.

  Background:
    Given a running attempt whose last earlier line, before the loaded window, is identical to the window's first line and has the same timestamp
    And the viewer has the Logs tab open on that window

  Scenario: Replaying the log does not duplicate a window line
    When the stream replays the log from its start and sends no new line
    Then the Logs tab shows the repeated line exactly once
    And the Logs tab shows each other window line exactly once

  Scenario: A new identical line after the replay is still shown
    When the stream replays the log from its start and then sends a new line identical to the repeated line
    Then the Logs tab shows the repeated line exactly twice

  Scenario: Guard - a new line with different content is still shown after the replay
    When the stream replays the log from its start and then sends a new line with different content
    Then the Logs tab shows the different line exactly once
    And the Logs tab shows the repeated line exactly once

  Scenario: Replaying the log a second time still shows no duplicates
    When the stream replays the log from its start twice and sends no new line
    Then the Logs tab shows the repeated line exactly once
    And the Logs tab shows each other window line exactly once
