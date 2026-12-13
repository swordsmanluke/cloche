Feature: The sweeper watches Docker's disk and checks it every few minutes
  The container sweeper measures the disk that holds Docker's data, not the
  disk that holds the daemon database, and checks its fullness every 10 to 15
  minutes so a disk that fills mid-day is cleaned up soon. The failed-container
  rule stays a daily sweep.

  Scenario: A disk that fills mid-day is cleaned up within a quarter hour
    Given the daily sweep has run and the disk was not full
    And a stopped container 5 hours old exists
    When the disk becomes 95 percent full and 15 minutes pass
    Then the 5 hour old container is deleted

  Scenario: The frequent disk check does not run the failed-container rule
    Given the daily sweep has run and the disk was not full
    And a failed container older than the keep days exists
    When 15 minutes pass
    Then the old failed container is kept
    When a day has passed since the last daily sweep
    Then the old failed container is deleted
