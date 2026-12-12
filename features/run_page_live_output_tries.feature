Feature: Run page live step output keeps order and separates tries
  While an attempt is running, the output the Run page shows for a step is
  built from the live log history. Lines published under both a run and its
  parent host run appear parent-first, and each try of a step that ran several
  times shows only that try's output.

  Scenario: Lines published under a host run and its called run appear parent-first
    Given a running attempt whose step "test" printed "from host run" under the host run and "from called run" under the run itself
    When the user opens the live run page 20 times and selects the "test" step each time
    Then every time the step detail Output shows "from host run" before "from called run"

  Scenario: The running try of a retried step shows only its own output
    Given a running attempt whose step "test" failed on try 1 printing "try one output" and is running try 2 printing "try two output"
    When the user opens the live run page and selects try 2 of the "test" step
    Then the live step detail Output shows "try two output"
    And the live step detail Output does not show "try one output"

  Scenario: The earlier try of a retried step shows only its own output
    Given a running attempt whose step "test" failed on try 1 printing "try one output" and is running try 2 printing "try two output"
    When the user opens the live run page and selects try 1 of the "test" step
    Then the live step detail Output shows "try one output"
    And the live step detail Output does not show "try two output"

  Scenario: A step that ran once still shows all its output (guard)
    Given a running attempt whose step "build" is running its only try and printed "line a" then "line b"
    When the user opens the live run page and selects the "build" step
    Then the live step detail Output shows "line a" before "line b"

  Scenario: Several steps on one page each show their own output
    Given a running attempt with steps "build", "lint" and "test" each printing their own name
    When the user opens the live run page
    Then selecting each step shows only that step's name in the live step detail Output
