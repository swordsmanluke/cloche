Feature: DRA wake-ups leave no Docker networks behind (wrapped_cloche-4qt)
  Every DRA wake creates a private cloche-dra-* egress network. Closing the
  wake, however it ended, must remove that network so repeated test runs never
  exhaust Docker's address pool.

  # L1: leak check reports leaked networks and the leaking path (red until L2).
  # L2: teardown fix makes these pass.

  Scenario: Closing a finished wake removes its network
    Given Docker and the DRA wake image are available
    And the cloche-dra-drawake networks present before the test are recorded
    When a DRA wake is started and then closed
    Then no new cloche-dra-drawake network remains

  Scenario: A wake whose start fails leaves no network behind
    Given Docker and the DRA wake image are available
    And the cloche-dra-drawake networks present before the test are recorded
    When a DRA wake fails to start
    Then no new cloche-dra-drawake network remains

  Scenario: A wake whose container was kept or stopped leaves no network behind
    Given Docker and the DRA wake image are available
    And the cloche-dra-drawake networks present before the test are recorded
    When a DRA wake is started, its container is stopped and the wake is closed
    Then no new cloche-dra-drawake network remains

  Scenario: A leak is reported with the networks and the path that leaked
    Given Docker and the DRA wake image are available
    And a wake path leaves a cloche-dra-drawake network behind
    When the leak check runs
    Then the failure lists the leaked network names
    And the failure names the path that leaked, "normal Close" or "failed Start"

  Scenario: Repeated wakes do not accumulate networks
    Given Docker and the DRA wake image are available
    And the cloche-dra-drawake networks present before the test are recorded
    When a DRA wake is started and closed twice in a row
    Then no new cloche-dra-drawake network remains

  Scenario: The leak check is skipped when Docker is unavailable
    Given Docker or the DRA wake image is not available
    When the leak check runs
    Then the test is skipped rather than failed
