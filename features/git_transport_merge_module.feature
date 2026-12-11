Feature: Git transport merge module (merge-result, discard-result)
  The merge module lands a finished run's branch onto the base branch as one
  squashed commit, creating a worktree only when a conflict needs resolving.

  # --- L1: clean squash landing ---

  Scenario: A cleanly merging run lands as one squashed commit with no worktree
    Given a project whose base branch has one commit
    And a run branch with three commits touching different files
    When the host workflow calls merge-result
    Then the base branch gains exactly one new commit containing all the run's changes
    And merge-result outputs the landed commit SHA as merged_sha
    And the landed commit message keeps every run commit's subject and body
    And the run branch no longer exists
    And no worktree was created

  Scenario: A base branch that moved during the merge is retried
    Given a project whose base branch has one commit
    And a run branch with a commit
    And the base branch advances while merge-result is running
    When the host workflow calls merge-result
    Then the base branch contains both the new base commit and one squashed commit for the run
    And no run changes are lost

  Scenario: A multi-repo run lands in every extracted repo
    Given a project with two extracted repos
    And each repo has a run branch with a commit
    When the host workflow calls merge-result
    Then each repo's base branch gains exactly one squashed commit for the run

  Scenario Outline: Landing works whether or not the daemon pre-created a worktree
    Given a project whose base branch has one commit
    And a run branch with a commit
    And a daemon-created run worktree is <state>
    When the host workflow calls merge-result
    Then the base branch gains exactly one squashed commit
    And no run worktree remains
    And the run branch no longer exists

    Examples:
      | state   |
      | present |
      | absent  |

  Scenario: cloche init produces a project that uses the module
    Given an empty directory
    When the user runs "cloche init"
    Then the host workflow calls merge-result and discard-result from the merge module
    And the merge module is vendored under .cloche/modules/merge
    And no scaffolded merge.py, cleanup.py or fix-merge.md is created

  Scenario: A symlink written by the container is refused
    Given a project whose base branch has one commit
    And a run branch with a commit
    And the container wrote a symlink to a host file where merge-result expects a file
    When the host workflow calls merge-result
    Then merge-result fails
    And the host file is not published or copied
    And the base branch is unchanged

  Scenario Outline: A run_base_branch that cannot be trusted lands nothing
    Given a project whose base branch has one commit
    And a run branch with a commit
    And <problem>
    When the host workflow calls merge-result
    Then merge-result fails
    And nothing lands and the run branch is kept

    Examples:
      | problem                                             |
      | run_base_branch cannot be read from the run context |
      | run_base_branch names the run branch itself         |

  # --- L2: conflicts, discard, doctor ---

  Scenario: A conflicting run gets an on-demand worktree and the fix lands as one squashed commit
    Given a project whose base branch has one commit
    And a run branch that conflicts with the base branch
    When the host workflow calls merge-result
    Then a worktree is created at the base tip with the conflict left in files
    And the fix-merge step resolves the conflict
    And the base branch gains exactly one squashed commit containing the resolution
    And the worktree is removed

  Scenario: A failed conflict fix leaves the base branch untouched
    Given a project whose base branch has one commit
    And a run branch that conflicts with the base branch
    And the fix-merge step fails to resolve the conflict
    When the host workflow calls merge-result
    Then merge-result fails
    And the base branch is unchanged
    And the worktree is removed

  Scenario: A multi-repo run with one conflicting repo lands in every repo
    Given a project with two extracted repos
    And one repo's run branch conflicts with its base branch
    When the host workflow calls merge-result
    Then the clean repo lands as one squashed commit without a worktree
    And the conflicting repo lands as one squashed commit after fix-merge

  Scenario: discard-result removes the run branch and any module-made worktree
    Given a project whose base branch has one commit
    And a run branch that conflicts with the base branch
    And the module has created a conflict worktree for it
    When the host workflow calls discard-result
    Then the run branch no longer exists
    And the worktree is removed
    And the base branch is unchanged

  Scenario: cloche doctor rejects a host git older than 2.38
    Given the host git version is 2.37
    When the user runs "cloche doctor"
    Then the doctor reports a git version failure mentioning 2.38
