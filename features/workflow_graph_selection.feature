Feature: Workflow graph node selection
  Clicking a node in the project workflow graph keeps it and its edges
  highlighted until the user deselects it.

  Scenario: Clicking a node keeps it and its edges highlighted after the pointer leaves
    Given the project workflows page shows a workflow graph with several steps
    When the user clicks the step "build"
    And the pointer leaves the step "build"
    Then the step "build" is selected
    And the incoming and outgoing edges of "build" are highlighted
    And the step inspector shows "build"

  Scenario: Clicking the selected node clears the selection
    Given the project workflows page shows a workflow graph with several steps
    And the user has clicked the step "build"
    When the user clicks the step "build"
    Then no step is selected
    And no edges are highlighted
    And the step inspector shows its empty state

  Scenario: Clicking a different node moves the selection
    Given the project workflows page shows a workflow graph with several steps
    And the user has clicked the step "build"
    When the user clicks the step "test"
    Then the step "test" is selected
    And the step "build" is not selected
    And the incoming and outgoing edges of "test" are highlighted
    And the edges of "build" are no longer highlighted

  Scenario: At most one step is ever selected
    Given the project workflows page shows a workflow graph with several steps
    When the user clicks the steps "build", "test" and "deploy" in turn
    Then exactly one step is selected
    And that step is "deploy"

  Scenario: Enter and Space toggle the selection like a click
    Given the project workflows page shows a workflow graph with several steps
    When the user presses Enter on the step "build"
    Then the step "build" is selected and its edges are highlighted
    When the user presses Space on the step "build"
    Then no step is selected
    When the user presses Space on the step "test"
    Then the step "test" is selected
    When the user presses Enter on the step "deploy"
    Then only the step "deploy" is selected

  Scenario: Hovering another step previews its wires and the selection returns on leave
    Given the project workflows page shows a workflow graph with several steps
    And the user has clicked the step "build"
    When the pointer hovers the step "test"
    Then the wires of "test" are highlighted
    When the pointer leaves the step "test"
    Then the incoming and outgoing edges of "build" are highlighted

  Scenario: The web dashboard documentation describes graph selection
    Then docs/web-dashboard.md says clicking a step selects it and clicking it again clears the selection
