Feature: System page settings and a daily sweeper for old containers
  Cloche's stopped containers are cleaned up automatically. The owner sets how
  long failed containers are kept, how full the disk may get, and how old a
  stopped container must be to be deleted when the disk is too full, all on the
  System page. The daemon honours changes without a restart.

  Scenario: The System page shows the three cleanup settings with their defaults
    Given a fresh daemon whose cleanup settings were never changed
    When the owner opens the System page for cleanup settings
    Then the cleanup settings show failed containers kept for 7 days
    And the cleanup settings show a disk fullness threshold of 90 percent
    And the cleanup settings show a full-disk container age of 4 hours

  Scenario: Changed settings are saved and shown again after a reload
    Given a fresh daemon whose cleanup settings were never changed
    When the owner saves cleanup settings of 3 days, 80 percent and 2 hours
    And the owner reopens the System page for cleanup settings
    Then the cleanup settings show failed containers kept for 3 days
    And the cleanup settings show a disk fullness threshold of 80 percent
    And the cleanup settings show a full-disk container age of 2 hours

  Scenario: The daily sweep deletes failed containers older than the keep days
    Given the keep setting is 7 days and the disk is not full
    And cloche has a stopped failed container 8 days old and another 6 days old
    When the daily sweep runs
    Then the 8 day old container is deleted
    And the 6 day old container is kept

  Scenario: A full disk deletes stopped containers older than the shorter age
    Given the disk threshold is 90 percent and the full-disk age is 4 hours
    And the disk is 95 percent full
    And cloche has stopped containers 5 hours old and 3 hours old
    When the sweep runs
    Then the 5 hour old container is deleted
    And the 3 hour old container is kept

  Scenario: A disk below the threshold triggers no full-disk deletion
    Given the disk threshold is 90 percent and the full-disk age is 4 hours
    And the disk is 60 percent full
    And cloche has a stopped container 5 hours old that is not a failed one past its keep days
    When the sweep runs
    Then the 5 hour old container is kept

  Scenario: The sweep never touches running containers or containers cloche did not create
    Given the disk is 99 percent full
    And cloche has a running container 30 days old
    And a container that cloche did not create stopped 30 days ago
    When the sweep runs
    Then the running container is kept
    And the foreign container is kept

  Scenario: New settings apply to the next sweep without restarting the daemon
    Given the daemon is running with the default cleanup settings
    And cloche has a stopped failed container 3 days old
    When the owner saves a keep setting of 2 days on the System page
    And the next sweep runs without a daemon restart
    Then the 3 day old container is deleted

  Scenario: The sweeper runs once a day
    Given the daemon has been running for 49 hours
    Then the sweeper has run at least twice and at most three times

  Scenario: The daemon log says what each sweep deleted and why
    Given the disk is 95 percent full
    And cloche has a stopped failed container 9 days old and a stopped container 5 hours old
    When the sweep runs
    Then the daemon log names each deleted container
    And the log gives the age reason for the old failed one and the full-disk reason for the other

  Scenario: The dashboard documentation describes the cleanup settings
    Given the dashboard documentation docs/web-dashboard.md
    When the System page section is read for cleanup
    Then it describes the three settings, their defaults, the daily sweep and the full-disk rule
