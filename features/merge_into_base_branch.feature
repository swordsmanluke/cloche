Feature: A run's results land on its base branch
  As a Cloche user stacking work on a branch
  I want a --base run to merge its result back into that branch
  So that main is left alone

  Scenario: cloche run --base develops and merges into that branch
    Given a landing project with "main" checked out and a branch "feature/a"
    When the user runs a develop-and-merge workflow with "--base feature/a"
    Then the landing branch "feature/a" gains exactly one squashed commit with the run's changes
    And the landing branch "main" is unchanged
