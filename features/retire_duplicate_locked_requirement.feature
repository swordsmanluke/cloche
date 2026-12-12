Feature: Only one active requirement states the locked-container guarantee
  req-1529 duplicated req-b5c0, the recorded successor of req-4e9a. The
  duplicate is retired through the intent CLI (superseded by req-b5c0, file
  kept), leaving a single active locked-container requirement.

  Scenario: Exactly one active requirement mentions locked containers
    Given the project's intent requirements for duplicate review
    When the user looks for active requirements mentioning "locked = true"
    Then exactly one is found and it is "req-b5c0"

  Scenario: The duplicate is superseded by the surviving requirement
    Given the project's intent requirements for duplicate review
    When the user inspects the duplicate requirement "req-1529"
    Then it is superseded by "req-b5c0"
    And its file is still tracked

  Scenario: The intent listing shows only req-b5c0 active for locked containers
    Given the project's intent requirements for duplicate review
    When the user runs "cloche intent" for duplicate review
    Then "req-1529" is listed as superseded and "req-b5c0" as active

  Scenario: The predecessor chain still ends at the surviving requirement
    Given the project's intent requirements for duplicate review
    When the user inspects the duplicate requirement "req-4e9a"
    Then it is superseded by "req-b5c0"

  Scenario: Requirements other than the duplicate are unchanged by its retirement
    Given the project's intent requirements for duplicate review
    When the user compares requirements with the parent of the retirement commit
    Then only "req-1529" and "req-b5c0" differ
