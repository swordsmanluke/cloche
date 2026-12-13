Feature: list-tasks carries each task's base branch

  As a Cloche user
  I want my task list to say which git branch each task is based on
  So that the task loop targets that branch without any extra step from me

  # ─── L1: the daemon reads base_branch from a list-tasks line ──────────────

  Scenario Outline: A bd base label reaches cloche status through a shipped script
    Given a project with the branch "release/1.x" that lists tasks with the <script>
    And bd holds a ready task labelled "base:release/1.x", a ready task with no base label and a task that is not ready
    When the user runs the shipped list-tasks script
    Then the labelled bd task is listed with base_branch "release/1.x"
    And the unlabelled bd task is listed with no base branch
    And the bd task that is not ready is not offered for dispatch
    When the loop dispatches the labelled bd task
    Then cloche status for the labelled bd task prints "Base:    release/1.x"

    Examples:
      | script                     |
      | cloche init scaffold       |
      | beads-tasks module         |
