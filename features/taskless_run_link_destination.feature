Feature: Following a task-less Recent row shows the run
  Clicking a task-less run in a project's Recent list must land on a page that
  actually shows that run, not bounce back to the project's Tasks page.

  Scenario: Following a task-less Recent row shows the run
    Given the project "alpha" has a task-less run "run-2" titled "Nightly cleanup"
    When I follow the Recent link for "run-2" on the "/alpha" page
    Then I end up on a page that shows run "run-2"
    And the page shows the title "Nightly cleanup"
    And I am not on the project's Tasks page

  Scenario: The run page shows the run's outcome
    Given the project "alpha" has a failed task-less run "run-3"
    When I follow the Recent link for "run-3" on the "/alpha" page
    Then the page shows run "run-3" as failed

  Scenario: Opening a task-less run by its legacy URL shows the run
    Given the project "alpha" has a task-less run "run-2" titled "Nightly cleanup"
    When I open "/runs/run-2" directly
    Then I end up on a page that shows run "run-2"

  Scenario: A run that belongs to a task still goes to its task page
    Given the project "alpha" has a recent run "run-1" for task "alpha-12"
    When I open "/runs/run-1" directly
    Then I end up on "/alpha/alpha-12"

  Scenario: An unknown run is reported as not found
    When I open "/runs/does-not-exist" directly
    Then the response is "not found"
