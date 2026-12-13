Feature: Run page steps table and step detail
  The lower half of the Run page lists the steps of one attempt on the left and
  shows the selected step's Input, Output and System log on the right. On narrow
  screens the two columns stack.

  # Scenarios run against a real seeded run. @L1 and @L2 record the layer that introduced each one; none is pending.

  @L1
  Scenario: Layout stacks on a phone-width screen
    Given a finished run with a failed step
    When the user opens the run page at 375px wide
    Then the steps table and step detail are stacked one above the other
    And the page does not scroll horizontally
