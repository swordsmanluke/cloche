Feature: Project page concurrency controls
  The project page has controls to raise or lower the project's concurrency,
  the number of slots the orchestration loop may use. The change applies in
  the running daemon at once and is runtime-only, like `cloche loop --max`:
  it is not written back to .cloche/config.toml.

  Background:
    Given a running daemon with a project whose concurrency is 3

  Scenario: The project page shows the concurrency with increase and decrease controls
    When the user opens the project page
    Then the page shows the project's concurrency as 3
    And the page has a control to increase concurrency
    And the page has a control to decrease concurrency

  Scenario: Increasing concurrency takes effect in the daemon at once
    When the user presses the increase concurrency control
    Then the project page shows the concurrency as 4
    And `cloche status` in the project reports 4 slots

  Scenario: Lowering concurrency below the busy count keeps active runs and blocks new starts
    Given 3 runs are active and a further task is ready
    When the user lowers the concurrency to 1
    Then all 3 active runs keep running
    And no new run starts while 2 or more runs are active
    And a new run starts once fewer than 1 run is active
