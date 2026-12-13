Feature: Logs tab SSE replay does not swallow new identical lines
  When the Logs tab of a live attempt connects to the log stream, the stream
  replays the log from its start, including lines the page already shows. A
  genuinely new line must still appear even if its type and content match a
  line that is already shown.

  Background:
    Given a running attempt with earlier log lines before a window whose first two lines are identical and share the window's first timestamp
    And the viewer has the Logs tab open on that window, which does not start at the beginning of the log

  Scenario: A new identical line streamed after a replay is shown
    When the stream replays the log from its start and then sends a new line identical to the window's first two lines
    Then the Logs tab shows that identical line three times

  Scenario: Guard - replaying the log twice does not duplicate lines
    When the stream replays the log from its start and sends no new line
    Then the Logs tab shows that identical line twice
    And the Logs tab shows the window's lines only once each

  Scenario: Guard - a new line with different content is still shown
    When the stream replays the log from its start and then sends a new line with different content
    Then the Logs tab shows the different line once
    And the Logs tab shows that identical line twice
