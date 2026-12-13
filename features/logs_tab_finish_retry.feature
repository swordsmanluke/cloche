Feature: Logs tab final row waits for the run to become terminal
  When the attempt stream reports done, the Logs tab refetches the run page to
  learn the outcome. If the run record is not yet terminal, or the refetch
  fails, the page tries again a few times after a short delay, so the final
  "Attempt ended" row names the outcome and Stop and the banner do not go stale.

  Scenario: A first refresh that still shows the run running is retried until the outcome is known
    Given a running attempt in follow mode whose run page still reads running after the stream is done for the finish retry feature
    When the stream reports done and the run becomes failed at "develop > test" at 09:20:03 for the finish retry feature
    Then the run page was fetched more than once for the finish retry feature
    And the closing row of the retried well reads "Attempt failed at develop > test · 09:20:03" for the finish retry feature
    And the page header no longer offers Stop after the retry for the finish retry feature

  Scenario: A failed refresh is retried and the final row still gets its outcome
    Given a running attempt in follow mode whose first run page fetch fails for the finish retry feature
    When the stream reports done and the run is already failed at "develop > test" at 09:20:03 for the finish retry feature
    Then the closing row of the retried well reads "Attempt failed at develop > test · 09:20:03" for the finish retry feature
    And the page header no longer offers Stop after the retry for the finish retry feature

  Scenario: A run that never becomes terminal stops being retried after a few attempts
    Given a running attempt in follow mode whose run page always reads running for the finish retry feature
    When the stream reports done and the viewer waits for the retries to finish for the finish retry feature
    Then the run page was fetched a bounded number of times, more than once and at most 10, for the finish retry feature
    And the page makes no further run page fetches for the finish retry feature

  Scenario: A run that is terminal on the first refresh is fetched once (guard)
    Given a running attempt in follow mode whose run page reads failed at "develop > test" at 09:20:03 for the finish retry feature
    When the stream reports done for the finish retry feature
    Then the run page was fetched exactly once for the finish retry feature
    And the closing row of the retried well reads "Attempt failed at develop > test · 09:20:03" for the finish retry feature
