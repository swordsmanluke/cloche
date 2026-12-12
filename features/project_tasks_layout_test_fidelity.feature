Feature: Project Tasks layout test uses real templates and realistic rows
  The 375px layout test for the project Tasks page must exercise the markup the
  server really renders, so template changes reach the test.

  Scenario: Every page state is rendered from the real templates
    Given the project Tasks page templates
    When the layout test fixtures are generated
    Then the head, repo tabs, attention, running, recent, skeleton and state-body fixtures come from rendering those templates

  Scenario: Changing a template changes what the layout test measures
    Given the layout test fixtures were generated from the templates
    When a class is renamed in a Tasks page template
    Then the regenerated fixtures contain the renamed class

  Scenario: Fixture drift from the templates is detected
    Given a hand-written fixture whose classes differ from the templates
    When the fixture drift check runs
    Then the check fails and names the drifted fixture

  Scenario: Recent table has several realistic data rows
    Given the Recent fixture
    Then it contains more than one data row besides the header
    And one row has a failed status pill
    And one row has a long workflow name

  Scenario: Recent table includes a very long unbroken title
    Given the Recent fixture
    Then one row has a task title with no break opportunities longer than the viewport width

  Scenario: Long Recent rows do not overflow at 375px
    Given the Recent table is rendered at a 375px viewport
    When the layout test measures the page
    Then the page has no horizontal scrolling
    And no Recent row extends past the viewport

  Scenario: The external-host test cannot pass vacuously
    Given the Tasks page is loaded in the browser at 375px
    When the test inspects the requests it observed
    Then at least one request was observed
    And no request went to another host

  Scenario: Layout test still passes end to end
    Given Chromium is installed
    When the web e2e suite runs
    Then all project Tasks layout tests pass
