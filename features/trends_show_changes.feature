Feature: Show changes toggle on Trends detail pages
  Scenario: A user turns on Show changes to see which commits landed in the period
    Given the Trends history has commits that changed prompts or workflows during the period
    When the user opens the Pass rate detail page and presses Show changes
    Then the main chart draws a dashed marker for each commit
    And a list under the chart gives each commit as sha, title and date, linking to See what changed
