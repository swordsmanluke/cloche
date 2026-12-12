Feature: Logs API step starts and live step output
  The attempt logs endpoint tells a client where each step begins, and shows
  the output of a step while it is still running.

  Scenario: A finished attempt lists where each step started
    Given a finished attempt that ran the steps "implement", "test" and "review"
    When the client requests the logs of that attempt
    Then the response has step_starts for "implement", "test" and "review" in that order
    And each step start gives the index of that step's first line in the log

  Scenario: A running attempt lists the steps started so far
    Given a running attempt that has started "implement" and "test" and has not reached "review"
    When the client requests the logs of that attempt
    Then the response has step_starts for "implement" and "test" only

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

  Scenario: Live output of a running step arrives on the stream
    Given a running attempt whose step "test" has not printed anything yet
    And the client is connected to the stream of that attempt
    When the step "test" prints "first live line"
    Then the stream delivers a line "first live line" for the step "test"

  Scenario: Live lines are in paged results and keep their order
    Given a running attempt with 150 lines of which the last 30 are live output of the step "test"
    When the client requests the logs of that attempt with limit 100
    Then the response holds the last 100 lines in order
    And the live lines are among them

  Scenario: Refetching from the last seen index returns no duplicates
    Given a running attempt and a client that has seen lines up to index 120
    And the step "test" prints 5 more lines
    When the client requests the logs of that attempt from the last seen index
    Then the response holds exactly the 5 new lines
    And none of the lines the client already has are repeated

  Scenario: Live lines are not duplicated once the step finishes
    Given a running attempt whose step "test" has printed 4 live lines
    When the step "test" finishes and its output is archived
    And the client requests the logs of that attempt
    Then each of the 4 lines appears exactly once
    And the step_starts index for "test" is unchanged
