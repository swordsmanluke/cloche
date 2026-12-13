Feature: Stacked branches, and where a run goes when no base is named

  As a Cloche user stacking work on branches
  I want every run to start from and land on a predictable branch
  So that I can build one change on another and leave main alone until I choose

  # A task picked up by the task loop with base_branch set is already covered
  # from seeding to landing by loop_task_base_branch.feature.

  # ─── L1: defaults, the stored base, help and docs ─────────────────────────

  Scenario: A stack of three branches accumulates the work below
    Given a stacked project with "main" checked out and a branch "feature/a" cut from it
    When cloche run develops and merges with "--base feature/a"
    And the user cuts "feature/b" from "feature/a"
    And cloche run develops and merges with "--base feature/b"
    And the user cuts "feature/c" from "feature/b"
    And cloche run develops and merges with "--base feature/c"
    Then each stacked run saw the work of every run below it
    And the stacked branch "feature/a" holds only the first run's work
    And the stacked branch "feature/b" holds the first and second runs' work
    And the stacked branch "feature/c" holds all three runs' work
    And the stacked branch "main" is unchanged
