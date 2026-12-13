Feature: Workflow graph orientation
  The project page's Workflows tab draws a workflow graph left to right when
  it fits the graph panel, and top to bottom when it would need scrolling.

  Scenario: Edge labels stay readable in the top-to-bottom drawing
    Given a workflow with twelve steps whose transitions have result labels
    When the Workflows tab renders it top to bottom
    Then every edge label is shown next to its edge
    And no edge label overlaps a step box or another label

  Scenario: Off-path lanes stay readable in the top-to-bottom drawing
    Given a workflow with twelve steps, a fix loop and an abort step
    When the Workflows tab renders it top to bottom
    Then the fix-loop and abort steps sit in separate lanes beside the spine
    And no step box overlaps another
