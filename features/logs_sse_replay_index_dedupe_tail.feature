Feature: Logs tab SSE dedupe stays correct when the stream replay starts mid-log
  The log stream replays only the last lines of a long log and announces how
  many it skipped (the meta event). The paged logs API numbers lines from the
  start of the whole log. The Logs tab must compare like with like, so new
  lines appear exactly once whether or not the stream replays from line zero,
  and whether or not the stream covers the same lines as the API.

  Background:
    Given a running attempt with 1500 log lines
    And the viewer has the Logs tab open on its last 100 lines

  Scenario: A tail-limited replay does not swallow new lines
    When the stream announces it skipped 500 lines, replays the last 1000 lines, and then sends a new line
    Then the Logs tab shows the new line exactly once

  Scenario: A tail-limited replay does not duplicate lines already shown
    When the stream announces it skipped 500 lines, replays the last 1000 lines, and sends no new line
    Then the Logs tab shows each of the last 100 lines exactly once
    And the Logs tab shows no line twice

  Scenario: Several new lines after a tail-limited replay all appear in order
    When the stream announces it skipped 500 lines, replays the last 1000 lines, and then sends 3 new lines
    Then the Logs tab shows the 3 new lines exactly once each, in order, after the last old line

  Scenario: A reconnect with a different skip count still shows no duplicates
    When the stream replays with 500 lines skipped, drops, and reconnects with 520 lines skipped after 20 more lines were logged
    Then the Logs tab shows each of those 20 lines exactly once
    And the Logs tab shows no line twice

  Scenario: A stream reset reconciles with the logs API
    Given the stream covers fewer lines than the logs API reports
    When the stream sends a reset event and then a new line
    Then the Logs tab fetches the lines from the end of the loaded window onward from the logs API
    And the Logs tab shows the new line exactly once
    And the Logs tab shows no line twice

  Scenario: Guard - a replay from the first line of a short log still shows no duplicates
    Given a running attempt with 80 log lines and the Logs tab open on all of them
    When the stream announces it skipped 0 lines, replays all 80 lines, and then sends a new line
    Then the Logs tab shows each of the 80 lines exactly once
    And the Logs tab shows the new line exactly once
