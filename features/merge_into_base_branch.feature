Feature: A run's results land on its base branch
  As a Cloche user stacking work on a branch
  I want a --base run to merge its result back into that branch
  So that main is left alone

  # ─── L1: merge-result honours run_base_branch (set by the test itself) ──────

  Scenario: The result lands on the base branch without touching the checkout
    Given a landing project with "main" checked out and uncommitted changes
    And a landing run based on the local branch "feature/a" with several commits
    And the landing run context names "feature/a" as run_base_branch
    When the landing host workflow calls merge-result
    Then the landing branch "feature/a" gains exactly one squashed commit with the run's changes
    And the landing branch "main", the index and the working tree are unchanged
    And the landing run branch no longer exists

  Scenario: A base branch that is checked out is updated along with its files
    Given a landing project with "feature/a" checked out and uncommitted changes
    And a landing run based on the local branch "feature/a" with several commits
    And the landing run context names "feature/a" as run_base_branch
    When the landing host workflow calls merge-result
    Then the landing branch "feature/a" gains exactly one squashed commit with the run's changes
    And the landing checkout shows the run's changes and keeps the uncommitted changes

  Scenario: A base branch that moves during the merge keeps both changes
    Given a landing project with "main" checked out
    And a landing run based on the local branch "feature/a" with several commits
    And the landing run context names "feature/a" as run_base_branch
    And the landing branch "feature/a" advances while merge-result is running
    When the landing host workflow calls merge-result
    Then the landing branch "feature/a" holds the new commit followed by one squashed commit for the run
    And the landing branch "main" is unchanged

  Scenario: A conflict with the base branch is resolved and landed there
    Given a landing project with "main" checked out
    And a landing run that conflicts with the local branch "feature/a"
    And the landing run context names "feature/a" as run_base_branch
    When the landing host workflow calls merge-result
    Then the landing conflict worktree starts at the tip of "feature/a"
    And merge-result publishes "feature/a" as base_branch
    And after fix-merge the resolution lands on "feature/a" as one squashed commit
    And the landing branch "main" is unchanged

  Scenario: A base branch known only on origin becomes a local branch
    Given a landing project with "main" checked out
    And a landing run based on "origin/feature/b" with no local "feature/b"
    And the landing origin cannot be fetched from or pushed to
    And the landing run context names "feature/b" as run_base_branch
    When the landing host workflow calls merge-result
    Then a local branch "feature/b" holds one squashed commit on top of "origin/feature/b"
    And the landing ref "origin/feature/b" is unchanged

  Scenario Outline: An unusable base branch fails the merge and keeps the work
    Given a landing project with "main" checked out
    And a landing run based on the local branch "feature/a" with several commits
    And the landing run context names "feature/a" as run_base_branch
    And before the merge "feature/a" <problem>
    When the landing host workflow calls merge-result
    Then the landing merge fails naming "feature/a"
    And no landing branch gains a commit
    And the landing run branch still exists

    Examples:
      | problem                            |
      | is gone both locally and on origin |
      | is checked out in another worktree |

  Scenario: Every repository of a multi-repo run lands on its own base branch
    Given a landing project with the repositories "api" and "web" each holding run work based on "feature/a"
    And the landing repository "web" has a detached HEAD
    And the landing run context names "feature/a" as run_base_branch
    When the landing host workflow calls merge-result
    Then "feature/a" in each landing repository gains exactly one squashed commit
    And no other landing branch or checkout changes

  Scenario: A conflict in one repository holds back every repository
    Given a landing project with the repositories "api" and "web" each holding run work based on "feature/a"
    And the run work in landing repository "web" conflicts with "feature/a"
    And the landing run context names "feature/a" as run_base_branch
    When merge-result reports the landing conflict
    Then "feature/a" has not moved in any landing repository
    And after fix-merge "feature/a" in each landing repository gains exactly one squashed commit

  Scenario: With no run_base_branch a conflict with local main is resolved and landed there
    Given a landing project with "develop" checked out
    And a landing run that conflicts with the local branch "main"
    And the landing run context has no run_base_branch, leaving "main" the default
    When the landing host workflow calls merge-result
    Then the landing conflict worktree starts at the tip of "main"
    And merge-result publishes "main" as base_branch
    And after fix-merge the resolution lands on "main" as one squashed commit
    And the landing branch "develop" is unchanged

  # ─── L2: the daemon publishes run_base_branch ─────────────────────────────

  Scenario: cloche run --base develops and merges into that branch
    Given a landing project with "main" checked out and a branch "feature/a"
    When the user runs a develop-and-merge workflow with "--base feature/a"
    Then the landing branch "feature/a" gains exactly one squashed commit with the run's changes
    And the landing branch "main" is unchanged

  Scenario: A run resumed at the merge step still lands on its base branch
    Given a landing project with "main" checked out and a branch "feature/a"
    And a develop-and-merge run with "--base feature/a" that failed at its merge step
    When the user resumes that landing run from the merge step
    Then the landing branch "feature/a" gains exactly one squashed commit with the run's changes
    And the landing branch "main" is unchanged

  Scenario: Without --base the result lands on local main
    Given a landing project with "main" checked out and a branch "feature/a"
    When the user runs a develop-and-merge workflow without --base
    Then the landing branch "main" gains exactly one squashed commit with the run's changes
    And the landing branch "feature/a" is unchanged
    And the landing run context has no run_base_branch
