Feature: Logs tab pagination and jump to older steps
  The Logs tab loads older lines as the viewer scrolls up, keeps the viewport
  steady while it does, lets the viewer jump to steps older than the loaded
  range, and handles page errors and the Errors only filter.

  Scenario: Scrolling near the top prefetches the previous 100 lines without moving the viewport
    Given a finished attempt with 350 log lines for the pagination feature
    And the viewer has opened its Logs tab showing lines 250 to 349
    And the viewer has scrolled up so that line 260 is at the top of the well
    When the viewer scrolls to within 300px of the top of the well
    Then the logs are requested again with end 250 and limit 100
    And a "Loading earlier lines" row shows while the page is loading
    And lines 150 to 249 are placed above line 250
    And line 260 is still at the same position in the viewport

  Scenario: Reaching the first line shows a Start of log row
    Given a finished attempt with 150 log lines for the pagination feature
    And the viewer has opened its Logs tab showing lines 50 to 149
    When the viewer scrolls to within 300px of the top of the well
    Then lines 0 to 49 are placed above line 50
    And the top row of the well reads "Start of log"
    And scrolling to the top again sends no further log request

  Scenario: A failed page fetch shows an inline Retry and recovers
    Given a finished attempt with 350 log lines for the pagination feature
    And the viewer has opened its Logs tab showing lines 250 to 349
    And the request for the previous page will fail
    When the viewer scrolls to within 300px of the top of the well
    Then an inline row with a "Retry" button replaces the "Loading earlier lines" row
    And the lines already loaded stay visible
    When the request for the previous page will succeed
    And the viewer activates "Retry"
    Then lines 150 to 249 are placed above line 250
    And the Retry row is gone

  Scenario: Jumping to a step older than the loaded range loads several pages and lands on its divider
    Given a finished attempt with 450 log lines whose step "implement" starts at line 40 for the pagination feature
    And the viewer has opened its Logs tab showing lines 350 to 449
    When the viewer clicks the "implement" step in the sidebar
    Then the sidebar item for "implement" shows a spinner while loading
    And the log pages from line 40 up to line 350 are loaded using the step's start index
    And the sidebar spinner is gone
    And the viewport lands on the divider row for "implement"
    And the "implement" sidebar item is marked current

  Scenario: Jumping to a step inside the loaded range loads nothing more
    Given a finished attempt with 350 log lines whose step "test" starts at line 300 for the pagination feature
    And the viewer has opened its Logs tab showing lines 250 to 349
    When the viewer clicks the "test" step in the sidebar
    Then no further log request is sent
    And the viewport lands on the divider row for "test"

  Scenario: Errors only with failed lines shows just those lines
    Given a finished attempt with 350 log lines of which 3 are failed lines for the pagination feature
    And the viewer has opened its Logs tab showing lines 250 to 349
    When the viewer turns on "Errors only"
    Then the "Errors only" toggle is pressed
    And the log well shows only failed lines

  Scenario: Errors only with no failed lines shows No failed lines
    Given a finished attempt with 350 log lines of which none are failed lines for the pagination feature
    And the viewer has opened its Logs tab showing lines 250 to 349
    When the viewer turns on "Errors only"
    Then the log well shows the message "No failed lines"
    When the viewer turns off "Errors only"
    Then the log well shows the loaded lines again
