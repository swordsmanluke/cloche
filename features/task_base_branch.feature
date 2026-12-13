Feature: Each task has a base branch

  As a Cloche user
  I want every task to carry the git branch its work is based on
  So that I can target a branch other than main by labelling the bd issue
  "base:<branch>", and be told at once when that branch does not exist

  # ─── L1: cloche status shows the base branch ──────────────────────────────

  Scenario: A task with no base branch set shows main
    Given a base-branch task titled "Fix the login page" with no base branch set
    When the user runs cloche status for the base-branch task
    Then the task status prints the line "Base:    main"
    And the task status still shows the title "Fix the login page"

  Scenario: A branch that exists only on origin is accepted
    Given a base-branch project where "release/2.x" exists only as "origin/release/2.x"
    And a tracker task labelled "base:release/2.x"
    When the task loop dispatches the labelled task
    Then a run is started for the labelled task
    And cloche status for the task prints the base line "Base:    release/2.x"

  Scenario: The base branch must exist in every repository the task selects
    Given a base-branch project with repositories "api" and "web"
    And the branch "release/1.x" exists in repository "api" only
    And a tracker task labelled "base:release/1.x" selecting repositories "api" and "web"
    When the task loop dispatches the labelled task
    Then the dispatch fails with an error naming "release/1.x" and repository "web"
    And no workflow step runs for the labelled task

  Scenario: Repositories the task does not select are not checked
    Given a base-branch project with repositories "api" and "web"
    And the branch "release/1.x" exists in repository "api" only
    And a tracker task labelled "base:release/1.x" selecting repository "api"
    When the task loop dispatches the labelled task
    Then a run is started for the labelled task
    And cloche status for the task prints the base line "Base:    release/1.x"

  Scenario: A task database from before base branches opens without manual steps
    Given a task database created before tasks had a base branch, holding a task titled "Old work"
    When the daemon starts on that task database
    And the user runs cloche status for the base-branch task
    Then the task status prints the line "Base:    main"
    And the task status still shows the title "Old work"
