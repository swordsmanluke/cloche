Feature: Malformed #step= hash does not break the Run page Logs tab
  A hash such as "#step=%" cannot be percent-decoded. It must be ignored as a
  bad hash and must never turn a successfully loaded log into the
  "Could not load the log" error state.

  Scenario: A malformed step hash still shows the log lines
    Given a finished attempt with logs available for the malformed-hash feature
    When the viewer opens the run page at "?tab=logs#step=%"
    Then the log well shows log lines
    And the logs tab does not show the "Could not load the log" error

  Scenario: A malformed step hash does not scroll to any step
    Given a finished attempt with logs available for the malformed-hash feature
    When the viewer opens the run page at "?tab=logs#step=%E0%A4%A"
    Then the log well shows log lines
    And the log well is not scrolled to any step divider

  Scenario: A well-formed step hash still jumps to its step (guard, keeps working)
    Given a finished attempt with logs available for the malformed-hash feature
    When the viewer opens the run page at "?tab=logs#step=test"
    Then the log well shows log lines
    And the log well is scrolled to the "test" step divider for the malformed-hash feature

  Scenario: A genuine log load failure still shows the error state (guard, keeps working)
    Given the logs API fails for the attempt in the malformed-hash feature
    When the viewer opens the run page at "?tab=logs#step=test"
    Then the logs tab shows the "Could not load the log" error
