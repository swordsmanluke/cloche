Feature: Tasks tab states, repo sub-tabs and old console removal
  As an operator I see clear loading, empty, running-empty and error states on a
  project's Tasks tab, can filter multi-repo projects by repository, and the old
  console is gone.

  # Design: docs/design/web-redesign.md, Project pages > Tasks.

  Scenario: Tasks tab shows live sections for a project with work
    Given a tabstate project "cloche" with one failed task, one running task and one finished task
    When the operator opens the tabstate page "/cloche"
    Then the tabstate page shows the sections "Needs attention", "Running" and "Recent"
    And each tabstate task title links to its task page

  Scenario: Loading shows a skeleton of three rows per section
    Given a tabstate project "cloche" whose task data is slow to arrive
    When the operator opens the tabstate page "/cloche"
    Then the tabstate page shows a skeleton of three rows in each section

  Scenario: A project with no tasks says so and offers Open Workflows
    Given a tabstate project "cloche" with no tasks
    When the operator opens the tabstate page "/cloche"
    Then the tabstate page shows "No tasks yet"
    And the tabstate page offers the action "Open Workflows" linking to "/cloche/workflows"

  Scenario: Running with nothing running reports a stopped loop and offers Start loop
    Given a tabstate project "cloche" with a stopped loop and only finished tasks
    When the operator opens the tabstate page "/cloche"
    Then the tabstate Running section shows "Nothing running" and "The loop is stopped"
    And the tabstate page offers the action "Start loop"

  Scenario: Running with nothing running while the loop is on says it is waiting
    Given a tabstate project "cloche" with a running loop and only finished tasks
    When the operator opens the tabstate page "/cloche"
    Then the tabstate Running section shows "Nothing running" and "Waiting for tasks"
    And the tabstate page does not offer the action "Start loop"

  Scenario: A load failure shows an error with Try again
    Given a tabstate project "cloche" whose tasks fail to load
    When the operator opens the tabstate page "/cloche"
    Then the tabstate page shows "Could not load tasks"
    And the tabstate page offers the action "Try again"

  Scenario: Multi-repo projects get repo sub-tabs that filter all sections
    Given a tabstate project "cloche" with repositories "api" and "web" and tasks in both
    When the operator opens the tabstate page "/cloche/web"
    Then the tabstate page shows repo sub-tabs "All", "api" and "web" with "web" selected
    And every tabstate section lists only tasks of repository "web"

  Scenario: Single-repo projects show no repo sub-tabs
    Given a tabstate project "cloche" with a single repository
    When the operator opens the tabstate page "/cloche"
    Then the tabstate page shows no repo sub-tabs

  Scenario: Accessibility and narrow screens
    Given a tabstate project "cloche" with one failed task, one running task and one finished task
    When the operator opens the tabstate page "/cloche" at 375px wide
    Then the tabstate page has no page-level horizontal overflow
    And the tabstate progress segments carry an image role with a step label
    And the tabstate All and Failed only toggle uses aria-pressed
    And the tabstate controls are at least 44px tall

  Scenario: The detail pane, ticker, shortcut footer and density toggle are gone
    Given a tabstate project "cloche" with one failed task, one running task and one finished task
    When the operator opens the tabstate page "/cloche"
    Then the tabstate page has no detail pane, activity ticker, shortcut footer or density toggle

  Scenario: No tracked file references the removed console assets
    When the tracked files are searched for the removed console assets
    Then console.html and static console scripts are not tracked
    And no tracked file references them
