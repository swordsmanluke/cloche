Feature: Status page lists every running run on the server
  The main Status page (/) lists every run the daemon has in state running,
  whoever started it and whether or not it belongs to a project, with the same
  columns as loop-started runs. The "N of M slots" count covers loop slots only.

  Scenario: A run started by hand appears in the Running table
    Given the daemon has a project whose loop is running with no loop slot in use
    And a run of workflow "dev" was started by hand with "cloche run dev --issue" for task "wrapped_cloche-8yc3"
    When the user opens the Status page
    Then the Running table has a row for task "wrapped_cloche-8yc3"
    And that row has the same columns as a loop-started row

  Scenario: A run still going after the loop is stopped appears in the Running table
    Given a project run is going in a loop slot for task "wrapped_cloche-wag9"
    And the project's loop is then stopped
    When the user opens the Status page
    Then the Running table has a row for task "wrapped_cloche-wag9"
    And the Status page does not say "Nothing is running or queued"

  Scenario: A run with no project is shown without a project link
    Given a running run named "user-k9ao" that belongs to no project
    When the user opens the Status page
    Then the Running table has a row for "user-k9ao"
    And that row has no project link

  Scenario: The slot count counts only loop slots
    Given a loop has 20 slots with one loop-started run in a slot
    And two running runs are outside any loop
    When the user opens the Status page
    Then the Running table has three rows
    And the page reports "Running 1 of 20 slots"

  Scenario: Runs that are not running are left out
    Given a finished run and a cancelled run exist on the server
    And one run is running outside any loop
    When the user opens the Status page
    Then the Running table has only the one running run

  Scenario: The live update also carries runs outside a loop
    Given the Status page is open with nothing running
    When a run starts outside any loop
    Then the Running table shows a row for it after the next live update
