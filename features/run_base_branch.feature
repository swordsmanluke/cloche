Feature: cloche run --base chooses the branch a run starts from

  As a Cloche user
  I want to run a workflow with --base <branch>
  So that I can build on a branch other than the one I have checked out

  # ─── L1: the flag is validated and stored on the task ─────────────────────

  Scenario: --base starts the run and is recorded on the task
    Given a run-base project with "main" checked out and the local branches "release/1.x" and "release/2.x"
    When the user runs cloche run with "--base release/1.x"
    Then the run-base command succeeds and a run is started
    And cloche status for the run-base task prints the line "Base:    release/1.x"
    When the user runs cloche run again for the same task with "--base release/2.x"
    Then cloche status for the run-base task prints the line "Base:    release/2.x"

  Scenario Outline: An unusable --base is refused before anything is created
    Given a run-base project with "main" checked out and the local branches "release/1.x" and "release/2.x"
    When the user runs cloche run with "<arguments>"
    Then the run-base command fails with an error mentioning "<offender>"
    And no run-base task, attempt or run is created

    Examples:
      | arguments          | offender    |
      | --base release/9.x | release/9.x |
      | --base -release    | -release    |
      | --base             | --base      |

  Scenario: The branch must exist in every repository the run selects
    Given a run-base project with the repositories "api" and "web"
    And the run-base branch "feature/a" exists in repository "api" only
    When the user runs cloche run with "--base feature/a"
    Then the run-base command fails with an error mentioning "feature/a"
    And the run-base command's error names the repository "web"
    And no run-base task, attempt or run is created

  # ─── L2: the run is seeded from the base branch ───────────────────────────

  Scenario: The run starts from the base branch and leaves the checkout alone
    Given a run-base project with "main" checked out
    And the branch "feature/a" holds a file that "main" does not have
    When the user runs a container workflow with "--base feature/a" to completion
    Then the container saw the file from "feature/a"
    And the parent of the run's result branch is the tip of "feature/a"
    And the host still has "main" checked out with its files unchanged

  Scenario: Without --base the run starts from local main
    Given a run-base project with "main" checked out
    And the branch "feature/a" holds a file that "main" does not have
    When the user runs a container workflow without --base to completion
    Then the container did not see the file from "feature/a"
    And the parent of the run's result branch is the tip of "main"

  Scenario: Only the selected nested repository starts from the base branch
    Given a run-base project with the repositories "api" and "web"
    And the branch "feature/a" in repository "api" holds a file that its checkout does not have
    When the user runs a container workflow with "--repos api --base feature/a" to completion
    Then the container saw the file from "feature/a" in repository "api"
    And the parent of the result branch in repository "api" is the tip of "feature/a"
    And repository "web", which "api" depends on, was seeded from the tip of "feature/a"
    And the project root was seeded from its current HEAD

  Scenario: A local branch wins over a differing origin branch, without fetching
    Given a run-base project with "main" checked out
    And the local branch "feature/a" differs from "origin/feature/a"
    And the run-base origin cannot be fetched from
    When the user runs a container workflow with "--base feature/a" to completion
    Then the parent of the run's result branch is the tip of "feature/a"

  Scenario: A branch known only as an origin tracking ref seeds the run
    Given a run-base project with "main" checked out
    And "feature/b" exists only as the tracking ref "origin/feature/b"
    When the user runs a container workflow with "--base feature/b" to completion
    Then the parent of the run's result branch is the tip of "origin/feature/b"

  Scenario: A container run started by a host workflow uses the same base
    Given a run-base project with "main" checked out
    And the branch "feature/a" holds a file that "main" does not have
    When the user runs a host workflow that starts a container run with "--base feature/a" to completion
    Then the container saw the file from "feature/a"
    And the parent of the run's result branch is the tip of "feature/a"

  Scenario: A base branch that disappears before seeding fails the run
    Given a run-base project with "main" checked out
    And the branch "feature/a" holds a file that "main" does not have
    And a host workflow that deletes "feature/a" and then starts a container run
    When the user runs that host workflow with "--base feature/a"
    Then the run-base run fails with an error naming "feature/a"
    And the container workflow never ran
