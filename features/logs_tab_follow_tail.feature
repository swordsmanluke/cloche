Feature: Logs tab follow tail, live stream and Stop control
  A running attempt's Logs tab opens in follow mode and shows lines and steps as
  they arrive on the attempt stream. Scrolling away turns Follow off, a dropped
  stream can be reconnected without duplicate lines, and the page header offers
  Stop with a confirm that names the attempt.

  Scenario: A running attempt opens pinned to the tail and appends live lines
    Given a running attempt with 200 log lines for the follow tail feature
    When the viewer opens its Logs tab for the follow tail feature
    Then the "Follow tail" toggle is pressed for the follow tail feature
    And the log well is scrolled to the last line for the follow tail feature
    And the page is connected to the stream of that attempt for the follow tail feature
    When the stream delivers 3 new lines for the follow tail feature
    Then the 3 lines are appended after the last line in time order for the follow tail feature
    And the log well is still scrolled to the last line for the follow tail feature

  Scenario: Scrolling up turns Follow off and counts new lines in a pill
    Given a running attempt shown in follow mode for the follow tail feature
    When the viewer scrolls up by hand for the follow tail feature
    Then the "Follow tail" toggle is not pressed for the follow tail feature
    When the stream delivers 4 new lines for the follow tail feature
    Then a pill reading "4 new lines ↓" shows at the bottom of the well for the follow tail feature
    And the viewport has not moved for the follow tail feature
    When the viewer clicks the new lines pill for the follow tail feature
    Then the log well is scrolled to the last line for the follow tail feature
    And the "Follow tail" toggle is pressed for the follow tail feature
    And the new lines pill is gone for the follow tail feature

  Scenario: Follow tail resumes pinning from the toggle
    Given a running attempt shown with Follow turned off by scrolling for the follow tail feature
    And the stream has delivered 2 new lines for the follow tail feature
    When the viewer activates "Follow tail" for the follow tail feature
    Then the log well is scrolled to the last line for the follow tail feature
    And the "Follow tail" toggle is pressed for the follow tail feature
    And the new lines pill is gone for the follow tail feature

  Scenario: The sidebar gains steps live and marks the current step running
    Given a running attempt that has started the step "implement" for the follow tail feature
    And the viewer has opened its Logs tab for the follow tail feature
    When the stream reports that the step "test" started for the follow tail feature
    Then the sidebar lists "implement" then "test" for the follow tail feature
    And the sidebar item for "test" has a "running" pill for the follow tail feature
    And the sidebar item for "implement" has no "running" pill for the follow tail feature

  Scenario: When the attempt ends the stream closes and a final row appears
    Given a running attempt in follow mode at the step "test" of "develop" for the follow tail feature
    When the attempt fails at "develop > test" at 09:20:03 for the follow tail feature
    Then the stream is closed for the follow tail feature
    And the "Follow tail" toggle is not pressed for the follow tail feature
    And the last row of the well reads "Attempt failed at develop > test · 09:20:03" for the follow tail feature
    And the Stop control is gone from the page header for the follow tail feature

  Scenario: A dropped stream shows a banner and Reconnect refetches without duplicates
    Given a running attempt in follow mode that has shown lines up to index 120 for the follow tail feature
    When the stream drops for the follow tail feature
    Then a banner reading "Live updates paused" with a "Reconnect" button shows for the follow tail feature
    When 5 more lines are written while the stream is down for the follow tail feature
    And the viewer activates "Reconnect" for the follow tail feature
    Then the logs are refetched from index 121 for the follow tail feature
    And the well shows each line exactly once, with the 5 new lines last, for the follow tail feature
    And the banner is gone for the follow tail feature
    And the page is connected to the stream of that attempt for the follow tail feature

  Scenario: Stop in the page header confirms by naming the attempt
    Given a running attempt "Attempt 3" of a task for the follow tail feature
    And the viewer has opened its Logs tab for the follow tail feature
    Then the page header has a "Stop" button outside the Logs tab for the follow tail feature
    When the viewer activates "Stop" for the follow tail feature
    Then a confirm dialog names "Attempt 3" and uses the Task page Stop wording for the follow tail feature
    When the viewer confirms for the follow tail feature
    Then a stop request is sent to the run stop endpoint for that run for the follow tail feature

  Scenario: Declining the Stop confirm stops nothing
    Given a running attempt "Attempt 3" of a task for the follow tail feature
    And the viewer has opened its Logs tab for the follow tail feature
    When the viewer activates "Stop" for the follow tail feature
    And the viewer cancels the confirm for the follow tail feature
    Then no stop request is sent for the follow tail feature
    And the attempt is still running for the follow tail feature
