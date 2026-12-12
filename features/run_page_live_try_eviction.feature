Feature: Live step tries stay correct when old broadcaster history is evicted
  The Run page tells the tries of a retried step apart by counting the
  step_started lines in the live log history. The history is capped and the
  oldest lines are evicted, so a try whose start line was evicted must not be
  mistaken for a later try. Its live output is simply not shown.

  Scenario: Selecting the running try shows its own output after try 1's history was evicted
    Given a running attempt whose step "test" ran try 1 and is running try 2 printing "try two output", and the live history evicted try 1's lines
    When the user opens the live run page and selects live try 2 of the "test" step
    Then the evicted-history Output shows "try two output"
    And the evicted-history Output does not show "try one output"

  Scenario: A try whose start was evicted shows no live output instead of another try's
    Given a running attempt whose step "test" ran try 1 and is running try 2 printing "try two output", and the live history evicted try 1's lines
    When the user opens the live run page and selects live try 1 of the "test" step
    Then the evicted-history Output does not show "try two output"
    And the evicted-history Output does not show "try one output"

  Scenario: With three tries and only the first evicted each remaining try shows its own output
    Given a running attempt whose step "test" ran tries 1 and 2 and is running try 3, and the live history evicted only try 1's lines
    When the user opens the live run page and selects live try 3 of the "test" step
    Then the evicted-history Output shows "try three output"
    And the evicted-history Output does not show "try two output"
    When the user selects live try 2 of the "test" step
    Then the evicted-history Output shows "try two output"
    And the evicted-history Output does not show "try three output"
    When the user selects live try 1 of the "test" step
    Then the evicted-history Output does not show "try two output"
    And the evicted-history Output does not show "try three output"
