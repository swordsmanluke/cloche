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

  Scenario: A task can be stacked on another task's unlanded branch
    Given a loop-base project with "main" checked out
    And another task's unlanded branch "vertical/other/layer-1" holds work that "main" does not have
    And a ready loop-base task whose base_branch field names "vertical/other/layer-1"
    When the task loop runs the loop-base task through develop and merge
    Then the loop-base container saw the work from "vertical/other/layer-1"
    And the loop-base branch "vertical/other/layer-1" gains exactly one commit with the run's changes
    And the loop-base branch "main" is unchanged

  Scenario: A task with no base branch builds on and lands on local main
    Given a loop-base project with "develop" checked out and a branch "main"
    And a ready loop-base task with no base branch
    When the task loop runs the loop-base task through develop and merge
    Then the loop-base branch "main" gains exactly one commit with the run's changes
    And the loop-base branch "develop" is unchanged
    And the loop-base run context has "run_base_branch" set to "main"
    And the loop-base run context has no "vertical_base_branch"
    And the loop-base run context has no "current_base_branch"

  Scenario Outline: An unusable base branch fails the dispatch and leaves the task unclaimed
    Given a loop-base project with "main" checked out
    And a ready loop-base task whose base_branch field names "<branch>"
    When the task loop tries to dispatch the loop-base task
    Then a failed loop-base dispatch is recorded naming "<branch>"
    And the loop-base task is not claimed
    And no loop-base workflow step runs

    Examples:
      | branch      |
      | release/9.x |
      | -release    |

  Scenario: A resumed loop run still lands on the base branch it started with
    Given a loop-base project with "main" checked out
    And the loop-base branches "feature/a" and "feature/b"
    And a loop-dispatched run based on "feature/a" that failed at its merge step
    And the loop-base task's base branch has since been changed to "feature/b"
    When the user resumes the loop-base run from the merge step
    Then the loop-base branch "feature/a" gains exactly one commit with the run's changes
    And the loop-base branch "feature/b" is unchanged
    And the loop-base branch "main" is unchanged

  # ─── L2: workflow scripts are told the base branch ────────────────────────
  # The vertical scripts live outside this repository. The workflows here stand
  # in for them: like those scripts, they read the two keys and default to main.

  Scenario: A vertical-style workflow builds its branches on the task's base and finalizes there
    Given a loop-base project with "main" checked out
    And the loop-base branch "feature/a" holds work that "main" does not have
    And a ready loop-base task whose base_branch field names "feature/a"
    When the task loop runs the loop-base task through a vertical-style workflow
    Then the test-plan, layer and docs branches contain the work from "feature/a"
    And the finalized changes are on "feature/a"
    And the loop-base branch "main" is unchanged

  Scenario: A run started with --base is told the base branch too
    Given a loop-base project with "main" checked out
    And the loop-base branches "feature/a" and "feature/b"
    When the user runs a key-reading workflow with "--base feature/a"
    Then the first step reads "feature/a" from "vertical_base_branch"
    And the first step reads "feature/a" from "current_base_branch"

  Scenario: Later steps keep what a script put in current_base_branch
    Given a loop-base project with "main" checked out
    And the loop-base branches "feature/a" and "feature/b"
    And a ready loop-base task whose base_branch field names "feature/a"
    And a workflow whose steps set "current_base_branch" to "feature/b" and later to ""
    When the task loop runs the loop-base task through that workflow
    Then the step after the first change reads "feature/b" from "current_base_branch"
    And the step after the second change reads "" from "current_base_branch"
    And every step reads "feature/a" from "vertical_base_branch"

  Scenario: A value set by hand before seeding is kept
    Given a loop-base project with "main" checked out
    And the loop-base branches "feature/a" and "feature/b"
    And a ready loop-base task whose base_branch field names "feature/a"
    And "vertical_base_branch" was set by hand to "feature/b" before the first step
    When the task loop runs the loop-base task through a key-reading workflow
    Then the first step reads "feature/b" from "vertical_base_branch"
    And the first step reads "feature/a" from "current_base_branch"
