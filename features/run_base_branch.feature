Feature: cloche run --base chooses the branch a run starts from

  As a Cloche user
  I want to run a workflow with --base <branch>
  So that I can build on a branch other than the one I have checked out

  # ─── L1: the flag is validated and stored on the task ─────────────────────

  Scenario: The run starts from the base branch and leaves the checkout alone
    Given a run-base project with "main" checked out
    And the branch "feature/a" holds a file that "main" does not have
    When the user runs a container workflow with "--base feature/a" to completion
    Then the container saw the file from "feature/a"
    And the parent of the run's result branch is the tip of "feature/a"
    And the host still has "main" checked out with its files unchanged
