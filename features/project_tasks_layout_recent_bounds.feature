Feature: Project Tasks layout test asserts Recent rows stay inside the 375px viewport
  The layout test must fail when a Recent row is wider than the phone viewport,
  must not skip silently when the pages could not be generated, and must not
  leave temp directories behind.

  Scenario: Ready state keeps every Recent row inside the viewport at 375px
    Given the Tasks page in the ready state is open in Chromium at 375px
    When the layout test measures every Recent row
    Then each Recent row's right edge is at or left of the window's inner width
    And the Recent table's scroll width is no larger than its client width

  Scenario: Running-empty state keeps every Recent row inside the viewport at 375px
    Given the Tasks page in the running-empty state is open in Chromium at 375px
    When the layout test measures every Recent row
    Then each Recent row's right edge is at or left of the window's inner width
    And the Recent table's scroll width is no larger than its client width

  Scenario: The measured rows include the long unbroken title and long workflow name
    Given the Tasks page in the ready state is open in Chromium at 375px
    When the layout test measures every Recent row
    Then at least one Recent row was measured
    And the measured rows include the row with the long unbroken title and the row with the long workflow name

  Scenario: A Recent row that overflows makes the layout test fail
    Given a Recent row is forced wider than the 375px viewport
    When the layout test measures every Recent row
    Then the layout test reports a failure naming the overflowing Recent row

  Scenario: The Go layout feature reports the same Recent row result as the browser test
    Given the browser layout test has measured the Recent rows
    When the Go layout feature checks that no Recent row extends past the viewport
    Then its verdict is taken from the browser test's measurement and not assumed

  Scenario: A page generation error fails the layout test when Chromium is available
    Given a Chromium browser is available to the layout test
    And generating the layout pages fails
    When the layout test runs
    Then the layout test fails and shows the generation error
    And it is not reported as skipped

  Scenario: A missing Chromium still skips the layout test
    Given Chromium is not installed
    When the layout test runs
    Then the layout test is reported as skipped

  Scenario: The fixture-drift scenario is gone from the fidelity feature
    Given the tracked feature files
    When they are searched for the fixture drift scenario
    Then no scenario compares a drift helper against hand-written inline strings

  Scenario: Temp directories are removed after the layout test finishes
    Given the layout test has generated its pages and rendered its fixtures
    When the e2e run finishes
    Then the generated pages directory no longer exists
    And every directory created while rendering no longer exists
