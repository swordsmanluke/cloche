Feature: Tasks picked by the task loop build on and land on their base branch

  As a Cloche user stacking work on a branch
  I want the task loop to run each ready task against that task's base branch
  So that the work builds on it and lands there, leaving main alone

  # ─── L1: the loop's runs seed from and land on the base branch ────────────

  Scenario Outline: A loop-dispatched task builds on its base branch and lands there
    Given a loop-base project with "main" checked out
    And the loop-base branch "feature/a" holds work that "main" does not have
    And a ready loop-base task whose <source> names "feature/a"
    When the task loop runs the loop-base task through develop and merge
    Then the loop-base container saw the work from "feature/a"
    And the loop-base branch "feature/a" gains exactly one commit with the run's changes
    And the loop-base branch "main" is unchanged

    Examples:
      | source            |
      | base_branch field |
      | base: label       |
