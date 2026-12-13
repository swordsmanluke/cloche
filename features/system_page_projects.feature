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
