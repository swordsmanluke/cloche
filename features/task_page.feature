Feature: Task page
  The Task page shows one task's status, history and related work, and lets
  the operator act on it (Run once, Release claim, Close in tracker).

  # L1 renders the page from fixture data; L2 replaces the fixtures with real
  # data and makes the actions work.

  Scenario: Page fits a phone screen
    Given the task page for task "demo-1" in project "cloche" is open
    When the viewport is 375 pixels wide
    Then the page does not scroll horizontally
    And every action is at least 44 pixels tall
