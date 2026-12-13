Feature: Attempt logs API merges live lines with the archive without loss or duplication
  The attempt logs endpoint combines archived full.log lines with live
  broadcaster lines. The merge must not confuse runs, steps or trimmed history.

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
