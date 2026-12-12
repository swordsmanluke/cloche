Feature: network_allow documentation and validation accuracy
  Documentation must say network_allow is enforced for locked containers,
  and "cloche validate" must catch mistaken container.locked and network_allow values.

  Scenario: workflows guide qualifies the unenforced network_allow statement
    Given the project documentation
    When I read the network_allow and memory notes in docs/workflows.md
    Then the unenforced claim for network_allow is qualified with "without locked = true"
    And the memory note still says memory has no effect

  Scenario: SAFETY guide qualifies every unenforced network_allow statement
    Given the project documentation
    When I read the network_allow statements in docs/SAFETY.md
    Then each statement that network_allow is not enforced is qualified with "without locked = true"

  Scenario: Docker Network Isolation section points at locked mode
    Given the project documentation
    When I read the Docker Network Isolation section of docs/SAFETY.md
    Then it names locked = true as the in-cloche mechanism for enforcing network_allow

  Scenario: validate accepts a locked container with a host allowlist
    Given a workflow with container locked = true and network_allow = ["example.com"]
    When I run "cloche validate"
    Then validation succeeds without warnings about network_allow

  Scenario Outline: validate accepts boolean locked values
    Given a workflow with container locked = <value>
    When I run "cloche validate"
    Then the network_allow validation succeeds

    Examples:
      | value |
      | true  |
      | false |

  Scenario: validate rejects a non-boolean locked value
    Given a workflow with container locked = "yes"
    When I run "cloche validate"
    Then the network_allow validation fails
    And the error mentions "locked" and that it must be true or false

  Scenario: validate warns that a wildcard network_allow entry is dropped
    Given a workflow with container locked = true and network_allow = ["*"]
    When I run "cloche validate"
    Then the network_allow validation succeeds
    And a warning says the "*" entry in network_allow is ignored

  Scenario: validate does not warn about wildcard when none is present
    Given a workflow with container network_allow = ["example.com", "api.example.org"]
    When I run "cloche validate"
    Then no warning mentions a wildcard
