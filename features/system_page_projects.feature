Feature: System page daemon header and Projects table with loop toggle
  As an operator I open the System page to see whether the daemon is healthy
  and which project loops are picking up work, and to stop or start a loop.

  Background:
    Given a System page daemon "v3.21.0" up 6 days 4 hours with dashboard on "localhost:8080"
    And a System page workspace of 16 projects where 5 have work running and 11 are idle

  Scenario: Daemon header shows state, version, uptime and dashboard address
    When the operator opens the System page
    Then the System page title is shown with the pill "Daemon running"
    And the System page header line reads "v3.21.0 · up 6d 4h · dashboard on localhost:8080"

  Scenario: Projects table lists each active project with its details
    When the operator opens the System page
    Then the System page shows a "Projects" panel with count 16
    And the panel hint reads "Stopping a loop only stops new tasks being picked up. Work in progress continues."
    And the System page columns are "Project, Loop, Right now, Concurrency, Task tracker, Workflows"
    And the System page row for "cloche" shows loop "Running", right now "5 running · 1 queued", concurrency "5 of 5", tracker "beads"

  Scenario: Idle projects are collapsed until requested
    When the operator opens the System page
    Then the System page shows 5 project rows
    And a "Show 11 idle projects" button is present with aria-expanded "false"
    When the operator activates "Show 11 idle projects"
    Then the System page shows 16 project rows
    And the button has aria-expanded "true"

  Scenario: Stopping a loop flips its pill and button label
    Given the System page loop for "cloche" is Running
    When the operator activates "Stop loop" for "cloche"
    Then the System page loop pill for "cloche" reads "Stopped"
    And the button for "cloche" reads "Start loop"

  Scenario: Starting a stopped loop flips it back
    Given the System page loop for "weave" is Stopped
    When the operator activates "Start loop" for "weave"
    Then the System page loop pill for "weave" reads "Running"
    And the button for "weave" reads "Stop loop"

  Scenario: Loop buttons are accessible
    When the operator opens the System page
    Then every loop button is at least 44px tall and keyboard focusable
    And each loop button's aria-label names its project

  Scenario: The page does not overflow at narrow and wide widths
    When the operator opens the System page at widths 375, 768 and 1440 pixels
    Then the page has no horizontal overflow
    And the Projects table scrolls inside its panel

  Scenario: Stopping a loop halts new pickups but in-flight work continues
    Given the System page project "cloche" has a task running and another ready
    When the operator activates "Stop loop" for "cloche"
    Then the running task keeps running to completion
    And the ready task is not picked up

  Scenario: Starting a loop resumes pickups
    Given the System page loop for "weave" is Stopped with a ready task
    When the operator activates "Start loop" for "weave"
    Then the ready task is picked up

  Scenario: Live data replaces sample data
    Given a System page daemon with real projects "alpha" (beads, 2 workflows) and "beta" (GitHub Issues, 3 workflows)
    When the operator opens the System page
    Then the System page lists exactly "alpha" and "beta" with their tracker and workflow counts

  Scenario: No projects offers a next action
    Given a System page daemon with no registered projects
    When the operator opens the System page
    Then the System page shows an empty state with a next action to add a project
