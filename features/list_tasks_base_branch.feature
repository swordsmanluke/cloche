Feature: list-tasks carries each task's base branch

  As a Cloche user
  I want my task list to say which git branch each task is based on
  So that the task loop targets that branch without any extra step from me

  # ─── L1: the daemon reads base_branch from a list-tasks line ──────────────

  Scenario: A base_branch field sets the task's base branch
    Given a list-tasks project with the branch "release/1.x"
    And list-tasks prints a task with base_branch "release/1.x" and no base label
    When the loop dispatches the listed task
    Then the listed task's run starts
    And cloche status for the listed task prints "Base:    release/1.x"

  Scenario: An empty base_branch field leaves the base label in charge
    Given a list-tasks project with the branch "release/1.x"
    And list-tasks prints a task with base_branch "" and the label "base:release/1.x"
    When the loop dispatches the listed task
    Then the listed task's run starts
    And cloche status for the listed task prints "Base:    release/1.x"

  Scenario: A later line with neither field nor label returns the task to main
    Given a list-tasks project with the branch "release/1.x"
    And a task already dispatched from a line with base_branch "release/1.x"
    When list-tasks prints that task with no base_branch and no base label
    And the loop dispatches the listed task
    Then the listed task's run starts
    And cloche status for the listed task prints "Base:    main"

  Scenario Outline: An unusable base_branch field stops the dispatch
    Given a list-tasks project with the branch "release/1.x"
    And list-tasks prints a task with base_branch "<branch>" and no base label
    When the loop dispatches the listed task
    Then the listed task's dispatch fails with an error mentioning "<branch>"
    And no step runs for the listed task

    Examples:
      | branch      |
      | release/9.x |
      | -release    |

  Scenario: A field and a label naming different branches stop the dispatch
    Given a list-tasks project with the branches "release/1.x" and "release/2.x"
    And list-tasks prints a task with base_branch "release/1.x" and the label "base:release/2.x"
    When the loop dispatches the listed task
    Then the listed task's dispatch fails with an error naming both "release/1.x" and "release/2.x"
    And no step runs for the listed task

  Scenario: Two base labels stop the dispatch even when the field is set
    Given a list-tasks project with the branches "release/1.x" and "release/2.x"
    And list-tasks prints a task with base_branch "release/1.x" and the labels "base:release/1.x" and "base:release/2.x"
    When the loop dispatches the listed task
    Then the listed task's dispatch fails with an error naming both "release/1.x" and "release/2.x"
    And no step runs for the listed task

  # ─── L2: the shipped beads scripts emit base_branch ───────────────────────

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

  Scenario Outline: Two bd base labels are passed on so the daemon rejects the task
    Given a project with the branches "release/1.x" and "release/2.x" that lists tasks with the <script>
    And bd holds a ready task labelled both "base:release/1.x" and "base:release/2.x"
    When the user runs the shipped list-tasks script
    Then the doubly labelled bd task is listed with both labels and no base branch
    When the loop dispatches the doubly labelled bd task
    Then the bd task's dispatch fails with an error naming both "release/1.x" and "release/2.x"
    And no step runs for the bd task

    Examples:
      | script                     |
      | cloche init scaffold       |
      | beads-tasks module         |
