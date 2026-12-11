Feature: cloche questions, the built-in judge and dra wait questions are removed
  Question asking moves to the saga module's ask steps. The old CLI commands,
  HTTP routes, built-in judge and questions wait are gone; projects migrate
  using the table in the module-workflows design, section 7.

  Scenario: cloche questions ask is an unknown command
    When the questions removal user runs "cloche questions ask"
    Then the command fails with an unknown command error
    And the output does not offer "questions" as a command

  Scenario Outline: the other questions subcommands are unknown too
    When the questions removal user runs "cloche questions <sub>"
    Then the command fails with an unknown command error

    Examples:
      | sub   |
      | await |
      | read  |
      | guide |

  Scenario: cloche dra wait questions is an unknown wait kind
    Given a DRA container with a wake-up run
    When the questions removal DRA runs "cloche dra wait questions"
    Then the command fails with an unknown command error

  Scenario Outline: the removed HTTP routes return 404
    Given the daemon web handler is serving a project "demo"
    When a client requests "<method> <path>"
    Then the response status is 404

    Examples:
      | method | path                                  |
      | POST   | /api/projects/demo/questions/ask      |
      | GET    | /api/projects/demo/questions/Q1       |
      | POST   | /api/dra/questions/ask                |
      | GET    | /api/dra/questions/Q1                 |

  Scenario: cloche tasks is unchanged
    Given a project whose task provider has two ready tasks
    When the questions removal user runs "cloche tasks"
    Then the questions removal command succeeds
    And the output lists both tasks

  Scenario: DRA task rules still apply
    Given a DRA with a task-creation rule from the DRA domain rules
    When the DRA creates a task that breaks the rule
    Then the task is refused with the rule's message

  Scenario: validate tells a project with [questions] judge how to migrate
    Given a project whose cloche config sets "[questions]" "judge = false"
    When the questions removal user runs "cloche validate"
    Then the output says to use env.SAGA_JUDGE = "off" on the bind or step instead

  Scenario: validate tells a project with its own judge workflow how to migrate
    Given a project with a workflow named "judge"
    When the questions removal user runs "cloche validate"
    Then the output says to move its prompt into the question module

  Scenario: no built-in judge exists and posting a question starts no judge run
    Given a project with the saga module bound as qa
    When an agent step ends "asked" with a question file
    Then no run of a workflow named "judge" is started by the daemon
    And the built-in workflow list does not contain "judge"

  Scenario: a questions wait pending at upgrade ends with a failed wait event
    Given a DRA has a questions wait recorded as pending before the upgrade
    When the daemon starts after the upgrade
    Then the wait ends with a failed wait event
    And the event message tells the DRA to use ask

  Scenario: docs mention the removed commands only as migration notes
    When the tracked docs are searched for "cloche questions", "dra wait questions" and "judge.md"
    Then every match is in a migration note
    And the migration table from design section 7 is present in docs/modules.md
