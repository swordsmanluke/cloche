Feature: Workflow graph orientation
  The project page's Workflows tab draws a workflow graph left to right when
  it fits the graph panel, and top to bottom when it would need scrolling.

  Scenario: A workflow that fits the panel is drawn left to right
    Given a workflow with three steps on its happy path
    When the Workflows tab renders it in a panel wide enough for the whole drawing
    Then the steps are laid out left to right along the happy-path spine
    And the graph does not scroll horizontally

  Scenario: A workflow wider than the panel is drawn top to bottom
    Given a workflow with twelve steps on its happy path
    When the Workflows tab renders it in a panel narrower than its left-to-right drawing
    Then the steps are laid out top to bottom along the happy-path spine
    And the graph is no wider than the panel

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

  Scenario: The orientation is chosen again when the panel is resized
    Given a workflow drawn left to right in a wide panel
    When the panel is resized to be narrower than the drawing
    Then the graph is redrawn top to bottom
    When the panel is resized back to a wide width
    Then the graph is redrawn left to right

  Scenario: The dashboard documentation describes both orientations
    When a person reads the web dashboard documentation
    Then it explains that large workflows are drawn top to bottom and others left to right
