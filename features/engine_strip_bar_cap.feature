Feature: Engine strip run history never overflows the screen
  The Status page engine strip draws one bar per finished run today. With
  hundreds of runs the strip runs off the right edge of the page.

  The two layout scenarios cannot be satisfied by reading the CSS text. No
  browser is available in the dev container, so their steps are bound, like
  project_tasks_layout_test.go, to a node layout test that is a deliverable of
  this task: a new internal/adapters/web/*-layout.test.js that renders the
  Status page with 236 runs at 1280px and 375px and asserts the strip's right
  edge and the document scrollWidth stay within the window. The steps check
  that this test exists and covers those widths and the 236-run day.

  Scenario: A day with several hundred runs draws only a capped number of bars
    Given 236 runs finished today, 178 of them passed
    When the Status page engine strip is rendered
    Then the Today widget draws fewer bars than there are runs
    And the number of bars drawn is at most the cap the strip allows

  Scenario: The bars drawn are the most recent runs
    Given 236 runs finished today, each at a different minute, with the oldest failed and the newest passed
    When the Status page engine strip is rendered
    Then the last bar drawn is the newest run
    And the oldest run has no bar
    And the bars are in oldest-to-newest order

  Scenario: The count text and aria-label still report the full totals
    Given 236 runs finished today, 178 of them passed
    When the Status page engine strip is rendered
    Then the Today widget text shows "178/236"
    And the Today widget aria-label says "178 of 236 runs passed"

  Scenario: A day with few runs still draws one bar per run (guard)
    Given 12 runs finished today, 9 of them passed
    When the Status page engine strip is rendered
    Then the Today widget draws 12 bars

  Scenario: The strip stays inside the viewport at desktop width
    Given 236 runs finished today
    When the Status page is laid out in a 1280px wide viewport
    Then the engine strip's right edge is within the viewport
    And the page has no horizontal scroll

  Scenario: The strip stays inside the viewport at 375px wide
    Given 236 runs finished today
    When the Status page is laid out in a 375px wide viewport
    Then the engine strip's right edge is within the viewport
    And the page has no horizontal scroll

  Scenario: The web dashboard docs, if they describe the engine strip, mention the cap
    Given the document docs/web-dashboard.md
    When it is checked for a description of the engine strip's run history bars
    Then it has no such description, or it says only the most recent runs are drawn and the counts show the full totals
