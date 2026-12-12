Feature: Logs tab dividers for back-to-back retries of the same step
  When a step runs several times in a row, the Logs tab must draw one divider per
  try, so every try listed in the step sidebar can be jumped to.

  Scenario: Back-to-back tries of one step each get their own divider
    Given a finished attempt where step "test" ran twice in a row, with output from each try
    When the retry viewer opens the logs tab of that attempt
    Then the log well has two dividers for "test", numbered try 1 and try 2
    And the retry sidebar lists "test" twice, as try 1 and try 2

  Scenario: Jumping to the second of two consecutive tries scrolls to its divider
    Given a finished attempt where step "test" ran twice in a row, with output from each try
    When the retry viewer opens the logs tab of that attempt
    And the retry viewer clicks the second "test" button in the sidebar
    Then the log well scrolls to the divider of try 2 of "test"
    And the second "test" sidebar button has aria-current set

  Scenario: A step link to the second try scrolls to its divider
    Given a finished attempt where step "test" ran twice in a row, with output from each try
    When the retry viewer opens the logs tab with the step link of try 2 of "test"
    Then the log well is scrolled to the divider of try 2 of "test"

  Scenario: Tries separated by another step still get one divider each
    Given a finished attempt where step "test" ran, then "fix", then "test" again
    When the retry viewer opens the logs tab of that attempt
    Then the log well has dividers for "test", "fix" and "test" in that order

  Scenario: Jumping to a try whose lines are not loaded gives feedback
    Given a finished attempt whose second try of "test" has no lines in the loaded window
    When the retry viewer opens the logs tab of that attempt
    And the retry viewer clicks the second "test" button in the sidebar
    Then the retry viewer sees a message that the try is not in the loaded lines
    And the log well does not move
