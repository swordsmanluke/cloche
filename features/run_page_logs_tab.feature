Feature: Run page Logs tab (static view)
  The lower section of the Run page has a Steps | Logs tab switcher. The Logs tab
  shows the last 100 lines of the attempt, interleaving system lines and step
  output, with a 220px step sidebar to jump to a step. Older-page loading and
  follow mode are later slices and are not part of this feature.

  Scenario: Logs tab has its own URL and Back returns to Steps
    Given a finished attempt with 300 interleaved log lines across steps "implement" and "test"
    When the viewer opens the attempt's run page for the logs-tab feature
    And the viewer activates the "Logs" tab
    Then the page address ends with "?tab=logs"
    And the "Logs" tab is the selected tab and the logs panel is shown
    When the viewer presses the browser Back button
    Then the "Steps" tab is the selected tab and the steps panel is shown
    And the page address has no "tab=" parameter

  Scenario: Opening a ?tab=logs link goes straight to the Logs tab
    Given a finished attempt with 300 interleaved log lines across steps "implement" and "test"
    When the viewer opens the attempt's run page with the query "?tab=logs"
    Then the "Logs" tab is the selected tab and the logs panel is shown

  Scenario: Logs tab shows the last 100 lines with header and step dividers
    Given a finished attempt with 300 interleaved log lines across steps "implement" and "test"
    When the viewer opens the attempt's run page with the query "?tab=logs"
    Then the log well shows exactly the last 100 lines of the attempt
    And the log header shows the line count and the toggles "Follow tail", "Errors only" and "Copy link"
    And each loaded step has a divider row reading "<step> · started <time>"
    And system lines and step output appear interleaved in timestamp order

  Scenario: Source is told apart by left bar, grey system background and source tag
    Given a finished attempt with 300 interleaved log lines across steps "implement" and "test"
    When the viewer opens the attempt's run page with the query "?tab=logs"
    Then system lines have a grey left bar, the grey "raised" background and the tag "system"
    And output lines of each step have the step's own hue bar, the normal background and a tag with the step's name
    And the two steps have different hues
    And the matching step in the sidebar carries the same hue bar

  Scenario: Source tags longer than 12 characters are truncated
    Given a finished attempt whose step is named "run-integration-suite" and has log output
    When the viewer opens the attempt's run page with the query "?tab=logs"
    Then that step's source tag text is "run-integrat…"
    And the tag's title attribute is "run-integration-suite"
    And the tag has a visually hidden label with the full name "run-integration-suite"

  Scenario: Step sidebar jumps to a loaded step
    Given a finished attempt with 300 interleaved log lines across steps "implement" and "test"
    When the viewer opens the attempt's run page with the query "?tab=logs"
    Then the step sidebar is 220px wide, on the left of the log well
    And the sidebar lists "implement" and "test" as buttons with a result pill and duration
    When the viewer clicks the "test" button in the step sidebar
    Then the log well scrolls to the "test" step divider
    And the "test" sidebar button has aria-current set
    When the viewer opens the attempt's run page with the query "?tab=logs#step=test"
    Then the log well is scrolled to the "test" step divider

  Scenario: Logs tab states are announced for empty, error and loading
    Given an attempt that has just been queued and has no log lines
    When the viewer opens the attempt's run page with the query "?tab=logs"
    Then the logs panel says "No log lines yet" and "Lines appear here once the attempt starts."
    Given the logs API fails for the attempt
    When the viewer opens the attempt's run page with the query "?tab=logs"
    Then the logs panel says "Could not load the log" and has a "Try again" button
    Given the logs API has not answered yet
    When the viewer opens the attempt's run page with the query "?tab=logs"
    Then the logs panel shows 12 skeleton rows

  Scenario: Tabs and log use the documented accessibility roles
    Given a finished attempt with 300 interleaved log lines across steps "implement" and "test"
    When the viewer opens the attempt's run page with the query "?tab=logs"
    Then the tab row has role "tablist" containing two elements with role "tab"
    And the active panel has role "tabpanel"
    And the log well has role "log" with aria-live "off" and is keyboard focusable
    And the "Follow tail" and "Errors only" toggles have aria-pressed
    And every log timestamp is a time element
    When the viewer presses the Right arrow key on the "Steps" tab
    Then the "Logs" tab is the selected tab and the logs panel is shown

  Scenario: Web dashboard documentation describes the Logs tab
    When the dashboard documentation is read for the logs-tab feature
    Then it describes the Steps and Logs tabs and the "?tab=logs" URL
    And it describes the "step_starts" field of the logs API
