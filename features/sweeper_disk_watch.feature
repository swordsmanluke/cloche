Feature: The sweeper watches Docker's disk and checks it every few minutes
  The container sweeper measures the disk that holds Docker's data, not the
  disk that holds the daemon database, and checks its fullness every 10 to 15
  minutes so a disk that fills mid-day is cleaned up soon. The failed-container
  rule stays a daily sweep.

  Scenario: The disk fullness comes from Docker's root directory
    Given Docker reports its root directory on a mount that is 95 percent full
    And the daemon database lives on a mount that is 10 percent full
    When the daemon starts its container sweeper
    Then the sweeper treats the disk as full

  Scenario: Without Docker's root directory the database disk is measured
    Given Docker cannot report its root directory
    And the daemon database lives on a mount that is 95 percent full
    When the daemon starts its container sweeper
    Then the sweeper treats the disk as full

  Scenario: A disk that fills mid-day is cleaned up within a quarter hour
    Given the daily sweep has run and the disk was not full
    And a stopped container 5 hours old exists
    When the disk becomes 95 percent full and 15 minutes pass
    Then the 5 hour old container is deleted

  Scenario: The frequent disk check leaves containers alone while the disk is not full
    Given the daily sweep has run and the disk was not full
    And a stopped container 5 hours old exists
    When 2 hours pass in 15 minute steps with the disk at 50 percent
    Then the 5 hour old container is kept

  Scenario: The frequent disk check does not run the failed-container rule
    Given the daily sweep has run and the disk was not full
    And a failed container older than the keep days exists
    When 15 minutes pass
    Then the old failed container is kept
    When a day has passed since the last daily sweep
    Then the old failed container is deleted

  Scenario: The documentation describes the disk and the frequent check
    When the owner reads the Container cleanup section of the dashboard documentation
    Then it says the disk measured is the one holding Docker's data
    And it says the disk fullness is checked every 10 to 15 minutes
    And it says the failed-container rule still runs daily
