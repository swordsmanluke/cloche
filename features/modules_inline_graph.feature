Feature: Modules tab shows the selected workflow's graph inline
  On the Modules tab, selecting a module's workflow draws its graph directly
  below that module instead of jumping to the Workflows tab.

  Scenario: Selecting a workflow shows its graph below its module
    Given a project whose Modules tab lists the modules "beads-tasks" and "saga"
    When the user opens the Modules tab and selects the workflow "claim-task" of "beads-tasks"
    Then the page stays on the Modules tab
    And the workflow graph of "claim-task" is drawn directly below the "beads-tasks" module
    And the "saga" module has no graph below it

  Scenario: A module shows at most one selected graph
    Given a project whose Modules tab lists the module "beads-tasks"
    And the user has selected the workflow "claim-task" of "beads-tasks"
    When the user selects the workflow "close-task" of "beads-tasks"
    Then exactly one graph is drawn below "beads-tasks"
    And that graph is the graph of "close-task"

  Scenario: Each module keeps its own selected graph
    Given a project whose Modules tab lists the modules "beads-tasks" and "saga"
    And the user has selected the workflow "claim-task" of "beads-tasks"
    When the user selects the workflow "ask" of "saga"
    Then the graph of "claim-task" is drawn below "beads-tasks"
    And the graph of "ask" is drawn below "saga"

  Scenario: Selecting the selected workflow again hides its graph
    Given a project whose Modules tab lists the module "beads-tasks"
    And the user has selected the workflow "claim-task" of "beads-tasks"
    When the user selects the workflow "claim-task" of "beads-tasks" again
    Then no graph is drawn below "beads-tasks"
    And the workflow "claim-task" is no longer shown as selected

  Scenario: The selection can be changed without scrolling to the Workflows tab
    Given a project whose Modules tab lists many modules
    And the user has selected a workflow of the last module
    Then the workflow chips of the last module are on the same page as its graph
    And no navigation to the Workflows tab happened

  Scenario: The documentation describes the inline graph
    Then docs/web-dashboard.md describes the inline graph on the Modules tab
    And docs/web-dashboard.md no longer says the Modules tab is not built yet
