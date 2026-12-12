Feature: Running tables show total elapsed time instead of a progress bar
  The Running table on the project Tasks tab and on the Status page comes from
  one template. It no longer has a Progress column, and a new Elapsed column
  after "In step" shows how long the task's current attempt has been running.

  Scenario: The project Tasks tab Running table has an Elapsed column after In step
    Given a project with a task running its second step of twelve
    When the user opens the project Tasks tab
    Then the Running table has no "Progress" header
    And the Running table header "Elapsed" comes directly after "In step" and before "Attempt"

  Scenario: Elapsed shows the total run time of the task's current attempt
    Given a project with a task whose current attempt started 3 minutes and 5 seconds ago
    And the task's current step started 20 seconds ago
    When the user opens the project Tasks tab
    Then the task's Elapsed cell shows about 3 minutes
    And the task's "In step" cell shows about 20 seconds

  Scenario: The Progress bar and step count are gone from the Tasks tab
    Given a project with a task running its fifth step of twelve
    When the user opens the project Tasks tab
    Then the page has no "Progress" column header
    And the page has no segmented progress bar
    And the page does not show "Step 5 of 12"
    And the task's "Current step" cell still names the step in progress

  Scenario: The Status page shows the same columns from the same template
    Given a project with a task running its fifth step of twelve
    When the user opens the Status page
    Then the Running table has an "Elapsed" column after "In step"
    And the page has no "Progress" column header
    And the page has no segmented progress bar

  Scenario: Elapsed restarts for a new attempt
    Given a project with a task on its second attempt that began 10 seconds ago
    And the task's first attempt began 1 hour ago
    When the user opens the project Tasks tab
    Then the task's Elapsed cell shows about 10 seconds

  Scenario: Queued rows and the empty state still render
    Given a project with a queued task and nothing running
    When the user opens the project Tasks tab
    Then the queued task is listed
    And the page shows no Running table headers

  Scenario: Code and styles used only by the progress bar are removed
    Given the repository's tracked web adapter files
    Then no tracked template, stylesheet or handler mentions the progress bar segments
    And the Running table template has no progress text or label fields

  Scenario: The dashboard documentation describes the Elapsed column
    Given the tracked file "docs/web-dashboard.md"
    Then it describes the Elapsed column of the Running table
    And it no longer describes a Progress column or segmented bar
