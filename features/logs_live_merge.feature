Feature: Attempt logs API merges live lines with the archive without loss or duplication
  The attempt logs endpoint combines archived full.log lines with live
  broadcaster lines. The merge must not confuse runs, steps or trimmed history.

  Scenario: Same-named step in a child run keeps its live lines
    Given an attempt whose host run has an archived step "build" with 2 lines
    And a child run of that attempt is live with its own step "build" emitting 3 lines
    When the client fetches the attempt logs
    Then the response contains the host's 2 archived lines and the child's 3 live lines exactly once each
    And the lines of each run appear in a stable order across repeated fetches

  Scenario: Refetching with from never duplicates or misses lines across runs
    Given an attempt with host and child runs that both have a step "build" and are live
    When the client fetches the logs, then refetches with from set to the number of lines it already saw
    Then the refetch returns only lines not seen before and no line is missing

  Scenario: Trimmed live history does not skip the wrong lines
    Given the live history for a step is capped and has dropped its oldest lines
    And the archive holds the full log for that step
    When the client fetches the attempt logs
    Then every archived line appears once and only genuinely newer live lines are appended

  Scenario: A step re-run while live shows both executions
    Given a step finished and was archived with 2 lines
    And the same step runs again and emits 2 new live lines
    When the client fetches the attempt logs
    Then the response contains the archived lines followed by the new live lines with none dropped

  Scenario: Live lines with an empty step name are not counted as a step
    Given live lines with an empty step name and a live step "test" with 2 lines
    And the archive holds 2 lines for step "test"
    When the client fetches the attempt logs
    Then the empty-name lines do not cause "test" lines to be dropped or duplicated

  Scenario: from greater than the total returns no lines
    Given an attempt log with 10 lines in total
    When the client fetches the logs with from set to 50
    Then the response is successful and contains no lines
    And the reported total is 10

  Scenario Outline: from combined with limit and end (from overrides limit, end still caps)
    Given an attempt log with 10 lines in total
    When the client fetches the logs with from <from>, limit <limit> and end <end>
    Then the response contains lines <first> through <last>

    Examples:
      | from | limit | end | first | last |
      | 4    | 3     | 10  | 4     | 9    |
      | 4    | 100   | 8   | 4     | 7    |
      | 8    | 5     | 10  | 8     | 9    |
