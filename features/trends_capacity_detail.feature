Feature: Trends detail page for Engine capacity
  Scenario: A user follows the Engine capacity card to see slots busy and runs waiting at a poll step
    Given the engine capacity history has samples where runs wait at a poll step
    When the user follows the Engine capacity card from the Trends overview
    Then the capacity detail page draws slots busy and poll waiting as two differently dashed lines
    And the by-project table shows the waiting-at-poll average and peak for each project
