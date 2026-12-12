Feature: Intent requirements no longer describe removed DRA behaviour
  As a maintainer I want the standing project requirements injected into agent
  prompts to match the product, so agents are not told to follow DRA behaviour
  (DRA directories, charter.md/notes.md, a locked-down DRA image) that was removed.

  Scenario: req-7eee is no longer an active requirement about DRA directories
    Given the project's intent requirements
    When the operator runs the intent command "cloche intent list"
    Then req-7eee is either absent from the active list or active with no mention of DRAs, charter.md or notes.md

  Scenario: The locked-down image requirement refers to the container lock setting
    Given the project's intent requirements
    When the operator reads the active requirement about locked-down containers
    Then it refers to container { locked = true } (req-b5c0) and not to a DRA image

  Scenario: No active requirement describes removed DRA behaviour
    Given the project's intent requirements
    When the operator lists the active requirements
    Then none of them describes DRA directories, a DRA image or the "dras" domain as current behaviour

  Scenario Outline: Triaged requirements are retired or reworded
    Given the project's intent requirements
    When the operator looks up requirement <id>
    Then it is not an active description of removed DRA behaviour

    Examples:
      | id       |
      | req-1e25 |
      | req-998a |
      | req-e32c |
      | req-72ff |
      | req-32fa |
      | req-4188 |
      | req-5565 |
      | req-7869 |
      | req-7b6d |
      | req-ae63 |
      | req-2501 |

  Scenario: Requirements unrelated to DRAs stay active
    Given the project's intent requirements
    When the operator lists the active requirements
    Then req-b5c0 is still active

  Scenario: Every requirement file is still valid
    Given the project's intent requirements
    When the operator runs the intent command "cloche intent list"
    Then the command succeeds and every requirement file parses
