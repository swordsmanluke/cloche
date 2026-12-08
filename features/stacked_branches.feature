Feature: Stacked branches, and where a run goes when no base is named

  As a Cloche user stacking work on branches
  I want every run to start from and land on a predictable branch
  So that I can build one change on another and leave main alone until I choose

  # A task picked up by the task loop with base_branch set is already covered
  # from seeding to landing by loop_task_base_branch.feature.

  # ─── L1: defaults, the stored base, help and docs ─────────────────────────

  Scenario Outline: With no base set, work starts from and lands on local main
    Given a stacked project with local "main" and "develop" checked out, each holding its own work
    When <starter> develops and merges a task with no base branch
    Then the stacked run saw the work from "main" and not the work from "develop"
    And the stacked branch "main" gains the run's changes
    And the stacked branch "develop" is unchanged

    Examples:
      | starter       |
      | cloche run    |
      | the task loop |

  Scenario: A repository with no local main uses its checked-out branch
    Given a stacked project with "master" checked out, no local "main" and a differing "origin/main"
    When cloche run develops and merges a task with no base branch
    Then the stacked run saw the work from "master" and not the work from "origin/main"
    And the stacked branch "master" gains the run's changes
    And no local stacked branch "main" exists
    When the user develops and merges the same task again with cloche run --issue
    Then the stacked branch "master" gains the run's changes

  Scenario: Each repository without a base picks its own default
    Given a stacked project whose repository "api" has local "main" and "develop" checked out
    And whose repository "web" has only "master"
    When cloche run develops and merges a task with no base branch
    Then in repository "api" the stacked branch "main" gains the run's changes
    And in repository "web" the stacked branch "master" gains the run's changes
    And in repository "api" the stacked branch "develop" is unchanged

  Scenario: cloche run --issue uses the task's stored base branch
    Given a stacked project with "main" checked out and a branch "feature/a" holding its own work
    And a stacked task whose stored base branch is "feature/a"
    When the user develops and merges that task with cloche run --issue
    Then the stacked run saw the work from "feature/a"
    And the stacked branch "feature/a" gains the run's changes
    And the stacked branch "main" is unchanged

  Scenario: --base replaces the task's stored base branch
    Given a stacked project with "main" checked out and the branches "feature/a" and "feature/b"
    And a stacked task whose stored base branch is "feature/a"
    When the user develops and merges that task with cloche run --issue and "--base feature/b"
    Then the stacked branch "feature/b" gains the run's changes
    And the stacked branch "feature/a" is unchanged
    And the stacked branch "main" is unchanged
    And the stacked task's base branch is now "feature/b"

  Scenario: A stored base branch that no longer exists is an error, not a fallback
    Given a stacked project with "main" checked out
    And a stacked task whose stored base branch is "feature/gone"
    When the user tries to run that task with cloche run --issue
    Then the stacked command fails with an error naming "feature/gone"
    And no stacked workflow step runs
    And the stacked branch "main" is unchanged

  Scenario: cloche help run explains base branches
    When the user asks for the help of "cloche run"
    Then the stacked help text mentions "--base", "base_branch", "main" and "--issue"
    And the stacked help text no longer says a bundled merge step lands on the checked-out branch

  Scenario: The usage guide explains base branches and stacking
    When the user reads the usage guide
    Then the usage guide mentions "--base", "base_branch" and "base:"
    And the usage guide has a section on stacking

  # ─── L2: end to end, seeding and landing ──────────────────────────────────

  Scenario: cloche run --base builds on that branch and lands there
    Given a stacked project with "main" checked out and a branch "feature/a" holding its own work
    When cloche run develops and merges with "--base feature/a"
    Then the stacked run saw the work from "feature/a"
    And the stacked branch "feature/a" gains the run's changes
    And the stacked branch "main" is unchanged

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
