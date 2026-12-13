Feature: Logs tab SSE dedupe stays correct when the stream is shorter than the logs API
  For a running attempt the logs API merges the host run, its child runs and
  archived lines, and counts every visible line. The live stream covers only the
  host run and may replay fewer lines than the API shows. It announces no skip
  and sends no reset. The Logs tab must still show each new line exactly once.

  Background:
    Given a running attempt whose logs API reports 1200 lines
    And the viewer opens the short-stream Logs tab on its last 100 lines

  Scenario: A stream shorter than the API, with no reset, does not swallow a new line
    When the stream replays only 900 lines without a skip announcement or reset, and then sends a new line
    Then the short-stream tab shows the new line exactly once

  Scenario: The tab catches up from the logs API when the stream falls short of it
    When the stream replays only 900 lines without a skip announcement or reset, and then sends a new line
    Then the short-stream tab fetches the lines from the end of the loaded window onward from the logs API
