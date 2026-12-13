Feature: Logs API step starts and live step output
  The attempt logs endpoint tells a client where each step begins, and shows
  the output of a step while it is still running.

  Scenario: A finished attempt lists where each step started
    Given a finished attempt that ran the steps "implement", "test" and "review"
    When the client requests the logs of that attempt
    Then the response has step_starts for "implement", "test" and "review" in that order
    And each step start gives the index of that step's first line in the log

  Scenario: Step starts stay correct when the log is paged
    Given a finished attempt with 250 log lines whose step "test" starts at line 180
    When the client requests the logs of that attempt with limit 100
    Then the response holds the last 100 lines
    And the step_starts still include "test" at index 180

  Scenario: Live output of a running step shows in the logs response
    Given a running attempt whose step "test" has printed "compiling package A" and "running 12 tests" and not yet finished
    When the client requests the logs of that attempt
    Then the lines include "compiling package A" and "running 12 tests" under the step "test"
    And the total counts those lines

  Scenario: Refetching from the last seen index returns no duplicates
    Given a running attempt and a client that has seen lines up to index 120
    And the step "test" prints 5 more lines
    When the client requests the logs of that attempt from the last seen index
    Then the response holds exactly the 5 new lines
    And none of the lines the client already has are repeated
