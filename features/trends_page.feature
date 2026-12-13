Feature: Trends page shows work cards and pass rate by day with change markers
  The Trends page answers "is the work getting better, and did our edits
  help?". Its Work cards show four measures compared with the previous period,
  and a pass rate by day chart has markers where prompts, scripts or workflows
  were edited.

  # L1 scenarios run on the built-in sample data; L2 scenarios use run history.

  Scenario: Trends shows the four Work cards with sample values
    Given the web dashboard has no run history
    When the user opens the Trends page
    Then the page shows a "Sample data" pill
    And the KPI card "Pass rate" shows "78%" with "up from 71% in the 30 days before"
    And the KPI card "Attempts per passed task" shows "1.6" with "down from 1.9"
    And the KPI card "Median task duration" shows "11m 20s" with "up from 10m 05s"
    And the KPI card "Tokens per passed task" shows "84k" with "down from 97k"

  Scenario: Pickers change the period and are accessible toggles
    Given the web dashboard has no run history
    When the user opens the Trends page
    Then the period pickers 7, 30 and 90 days are pressable toggles at least 44px tall
    When the user picks the "7 days" period
    Then the address query includes the 7 day period
    And the KPI comparison lines say "7 days before"
    And "7 days" is the pressed period toggle

  Scenario: Project and workflow pickers narrow the page
    Given the web dashboard has no run history
    When the user opens the Trends page
    Then a Project picker and a Workflow picker are shown
    When the user picks the workflow "develop"
    Then the address query includes the workflow "develop"
    And the "develop" workflow picker is shown as selected

  Scenario: The pass rate chart states its trend in words
    Given the web dashboard has no run history
    When the user opens the Trends page
    Then the pass rate by day chart is an image with a text label that states the trend
    And the chart's vertical axis runs from 0 to 100 percent

  Scenario: Edits appear as dashed markers on the chart
    Given the web dashboard has no run history
    When the user opens the Trends page
    Then the chart has a dashed marker labelled "implement.md edited"
    And the chart has a dashed marker labelled "develop.cloche edited"

  Scenario: The page fits a phone screen
    Given the web dashboard has no run history
    When the user opens the Trends page at 375 pixels wide
    Then the page does not scroll horizontally
    And the pass rate chart scrolls inside its own panel

  Scenario: Real run history replaces the sample data
    Given the project has finished runs over the last 30 days
    And the prompt "implement.md" was edited 10 days ago
    When the user opens the Trends page
    Then the page does not show the "Sample data" pill
    And the KPI cards show values computed from those runs
    And the chart has a dashed marker labelled "implement.md edited"

  Scenario: A period with no passed tasks shows dashes instead of broken numbers
    Given the project has finished runs in the period but none passed
    When the user opens the Trends page
    Then the KPI card "Pass rate" shows "0%"
    And the KPI cards "Attempts per passed task" and "Tokens per passed task" show a dash
    And no KPI card shows "NaN" or "Infinity"

  Scenario: Empty history shows sample data and a next action
    Given the web dashboard has no run history
    When the user opens the Trends page
    Then the page shows a "Sample data" pill
    And the page offers a next action for getting real data
