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

  Scenario: Several new lines after a shorter stream all appear once, in order
    When the stream replays only 900 lines without a skip announcement or reset, and then sends 3 new lines
    Then the short-stream tab shows the 3 new lines exactly once each, in order, after the last old line
    And the short-stream tab shows no line twice

  Scenario: A shorter stream does not duplicate lines already shown
    When the stream replays only 900 lines without a skip announcement or reset, and sends no new line
    Then the short-stream tab shows each of the last 100 lines exactly once

  Scenario: The tab catches up from the logs API when the stream falls short of it
    When the stream replays only 900 lines without a skip announcement or reset, and then sends a new line
    Then the short-stream tab fetches the lines from the end of the loaded window onward from the logs API

  Scenario: A reconnect to a shorter stream still shows new lines once
    When the stream replays only 900 lines, drops, and reconnects with 5 more lines logged and still no skip announcement or reset
    Then the short-stream tab shows each of those 5 lines exactly once
    And the short-stream tab shows no line twice

  Scenario: Guard - a stream that matches the API line for line keeps working
    Given a running attempt whose stream covers exactly the lines the logs API reports
    When the stream replays all of them without a skip announcement, and then sends a new line
    Then the short-stream tab shows the new line exactly once
    And the short-stream tab shows no line twice
