Feature: Daemon startup sweeps orphaned support services and networks

  As a Cloche operator
  I want cloched to remove support services and networks left behind by attempts
  that died with the previous daemon
  So that a daemon restart never leaks containers or networks

  # ─── L1: sweep decision logic and daemon wiring (fake Docker) ────────────

  Scenario: Services and network of an attempt orphaned by a restart are removed
    Given attempt "a-1" has service containers "db" and "cache" and an empty network
    And attempt "a-1" is not running in the store
    When cloched starts up
    Then the services of attempt "a-1" are removed
    And the network of attempt "a-1" is removed
    And the sweep startup output contains "startup: removed services of 1 orphaned attempt(s)"

  Scenario: Services of a running attempt are left untouched
    Given attempt "a-2" has service containers "db" and an empty network
    And attempt "a-2" is running in the store
    When cloched starts up
    Then the services of attempt "a-2" survive
    And the network of attempt "a-2" survives

  Scenario: Services started with --keep-container survive the sweep
    Given attempt "a-3" has service containers "db" labelled keep=true and an empty network
    And attempt "a-3" is not running in the store
    When cloched starts up
    Then the services of attempt "a-3" survive

  Scenario: A network still attached to a stopped agent container survives
    Given attempt "a-4" has service containers "db" and a network with a stopped agent container attached
    And attempt "a-4" is not running in the store
    When cloched starts up
    Then the services of attempt "a-4" are removed
    And the network of attempt "a-4" survives

  Scenario: One failing removal does not stop the sweep of other attempts
    Given attempt "a-5" has service containers "db" and an empty network
    And attempt "a-6" has service containers "db" and an empty network
    And attempt "a-5" is not running in the store
    And attempt "a-6" is not running in the store
    And removing containers of attempt "a-5" fails
    When cloched starts up
    Then the services of attempt "a-6" are removed
    And the sweep startup output warns "failed to sweep orphaned services"

  Scenario: A Docker failure during the sweep is only a startup warning
    Given Docker cannot list containers
    When cloched starts up
    Then the sweep startup output warns "failed to sweep orphaned services"
    And cloched finishes starting up

  Scenario: Nothing to sweep produces no startup output
    Given no labelled containers or networks exist
    When cloched starts up
    Then the sweep startup output does not mention orphaned attempts
    And cloched finishes starting up

  # ─── L2: real Docker CLI path and store-backed running check ─────────────

  Scenario: An attempt left running by the old daemon is failed then swept
    Given the store has attempt "a-7" left running by the previous daemon
    And attempt "a-7" has service containers "db" and an empty network in Docker
    When cloched starts up against the Docker CLI
    Then attempt "a-7" is failed in the store
    And the services of attempt "a-7" are removed
    And the network of attempt "a-7" is removed

  Scenario: Keep and attached-network protections hold through the Docker CLI
    Given Docker holds a kept service of an orphaned attempt "a-8"
    And Docker holds a network of orphaned attempt "a-9" with a stopped agent container attached
    When cloched starts up against the Docker CLI
    Then the kept service of attempt "a-8" survives
    And the network of attempt "a-9" survives
