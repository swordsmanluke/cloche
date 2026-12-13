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
