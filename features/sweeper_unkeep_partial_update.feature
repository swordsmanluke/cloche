Feature: Releasing a kept container changes only the kept flag
  When the sweeper releases a kept container it must set only the kept flag to
  false in a single store write, so a daemon change made between the sweeper's
  read and its write is never lost.

  Scenario: A run change landing between the sweeper's read and write survives the release
    Given an unkeep sweeper has a kept container whose run is running
    And the daemon marks the run failed with a new error after the sweeper has read it
    When the unkeep sweeper releases the kept flag
    Then the unkeep run no longer has its kept flag
    And the unkeep run is still failed with the daemon's error

  Scenario: Releasing the kept flag leaves every other field of the run untouched
    Given an unkeep sweeper has a kept container whose run has a title, a start time and a completion time
    When the unkeep sweeper releases the kept flag
    Then the unkeep run no longer has its kept flag
    And the unkeep run keeps its title, start time and completion time

  Scenario: Releasing the kept flag only affects the named attempt
    Given an unkeep sweeper has kept containers for two attempts of one task
    When the unkeep sweeper releases the kept flag of the first attempt
    Then the first attempt no longer has its kept flag
    And the second attempt still has its kept flag
