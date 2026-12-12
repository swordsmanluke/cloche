Feature: Stale DRA intent feature steps check the id they are given
  As a maintainer I want the stale-DRA intent scenarios to check exactly the
  requirement each Examples row names, and to find the locked-container
  requirement by id, so a failure points at the right requirement.

  Scenario: Each Examples row checks only its own requirement id
    Given the project's intent requirements
    When the stale-DRA outline runs for the id "req-1e25"
    Then only requirement "req-1e25" is checked

  Scenario: A stale requirement fails only its own Examples row
    Given the project's intent requirements
    And requirement "req-998a" is an active description of removed DRA behaviour
    When the stale-DRA outline runs for the id "req-1e25"
    Then the row passes
    When the stale-DRA outline runs for the id "req-998a"
    Then the row fails naming "req-998a"

  Scenario: An unknown id in an Examples row fails with a clear message
    Given the project's intent requirements
    When the stale-DRA outline runs for the id "req-0000"
    Then the row fails naming "req-0000"

  Scenario: The locked-container requirement is looked up by id
    Given the project's intent requirements
    When the locked-container requirement is looked up
    Then the requirement found is "req-b5c0"

  Scenario: Another active requirement describing a locked DRA image is rejected
    Given the project's intent requirements
    And another active requirement describes a locked DRA image
    When the locked-container requirement is looked up
    Then the lookup fails naming the other requirement

  Scenario: Rewording req-b5c0 does not break the lookup
    Given the project's intent requirements
    And req-b5c0 no longer contains the words "locked" and "no-new-privileges"
    When the locked-container requirement is looked up
    Then the requirement found is "req-b5c0"

  Scenario: The existing stale-DRA scenarios all still pass
    Given the project's intent requirements
    When the stale-DRA feature is run
    Then every scenario in it passes
