Feature: Run page steps table and step detail
  The lower half of the Run page lists the steps of one attempt on the left and
  shows the selected step's Input, Output and System log on the right. On narrow
  screens the two columns stack.

  # Scenarios run against a real seeded run. @L1 and @L2 record the layer that introduced each one; none is pending.

  @L1
  Scenario: Steps table lists every step with type, times, duration, result and tokens
    Given a finished run whose develop workflow failed at the test step
    When the user opens the run page
    Then the steps table has the columns Step, Type, Started, Duration, Result and Tokens
    And child steps are indented under their parent step
    And each step's result is shown as a word: success, fail, give-up or not run
    And each step's duration has a bar proportional to the longest step

  @L1
  Scenario: Retry steps are named with their try number
    Given a finished run where the fix step ran twice
    When the user opens the run page
    Then the steps table shows "fix · try 1 of 2" and "fix · try 2 of 2"

  @L1
  Scenario: Selecting a step shows its detail
    Given a finished run whose develop workflow failed at the test step
    When the user opens the run page
    And the user clicks the "test" row in the steps table
    Then the "test" row is marked as selected
    And the step detail shows the name "test" with a "fail" result
    And the step detail has a one-line summary with type, start and end times, duration, exit code and next step
    And the step detail shows the step path
    And the step detail has a Copy link button

  @L1
  Scenario: Step detail says which file revision ran and links to what changed
    Given a run where step "test" ran with develop.cloche at revision "e0ad5d4" and the current revision is "4b1c9aa"
    When the user selects the "test" step
    Then the step detail says "Ran with develop.cloche @ e0ad5d4. The current version is 4b1c9aa."
    And the note has a "See what changed" link

  @L1
  Scenario: Input, Output and System log tabs toggle
    Given the user has selected the "test" step on the run page
    When the user presses the "Input" tab
    Then the "Input" tab has aria-pressed "true" and the other tabs have aria-pressed "false"
    And the input shows the command, working directory, container, environment variable count and wires
    When the user presses the "System log" tab
    Then the "System log" tab has aria-pressed "true"
    And the system log shows the daemon's lines for the step's start-to-end window

  @L1
  Scenario: Output highlights failed lines and jumps to the first failure
    Given the user has selected the failed "test" step on the run page
    When the user views the Output tab
    Then the output shows a line count
    And lines from the failure are highlighted as failed
    And long output lines wrap instead of scrolling sideways
    When the user clicks "Jump to first failure"
    Then the first failed line is scrolled into view

  @L1
  Scenario: Agent step input shows the full prompt as sent
    Given the user has selected an agent step on the run page
    When the user presses the "Input" tab
    Then the full prompt sent to the agent is shown

  @L1
  Scenario: Layout stacks on a phone-width screen
    Given a finished run with a failed step
    When the user opens the run page at 375px wide
    Then the steps table and step detail are stacked one above the other
    And the page does not scroll horizontally

  @L2
  Scenario: A real failed run shows its actual steps, output and logs
    Given a real finished run whose test step exited with code 1
    When the user opens the run page and selects the "test" step
    Then the steps table lists the steps the run actually executed with their recorded durations, results and tokens
    And the Output tab shows that step's log with the first failure marked
    And the System log tab shows only daemon lines inside the step's time window

  @L2
  Scenario: A step can be shared by link
    Given a real finished run
    When the user opens the run page with a step chosen in the URL
    Then that step is selected and its detail is shown
    And "Copy link" copies a URL that selects the same step

  @L2
  Scenario: An unknown step id explains what to do next
    Given a real finished run
    When the user opens the run page with a step id that does not exist
    Then the step detail shows a clear "step not found" error
    And the error offers a next action, such as selecting a step from the table

  @L2
  Scenario: A step with no recorded output or logs shows an actionable empty state
    Given a real run whose selected step has no output or system log lines
    When the user views the Output and System log tabs
    Then each tab says nothing was recorded and suggests what to check next
