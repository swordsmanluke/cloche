Feature: Intent requirements describing removed DRAs are retired
  DRAs were removed. Their intent requirements are retired through the intent
  CLI (never by deleting files), and the lock-down guarantee they carried
  survives in a locked-container requirement.

  Scenario: None of the stale DRA requirements is active
    Given the project's intent requirements
    When the user lists the stale DRA requirements
    Then none of them has the status "active"

  Scenario: The intent listing shows the stale requirements as retired
    Given the project's intent requirements
    When the requirements user runs "cloche intent"
    Then each stale DRA requirement is listed as retired

  Scenario: Retired requirements keep their files
    Given the project's intent requirements
    When the stale DRA requirements have been retired
    Then every stale DRA requirement still has a file in the requirements directory

  Scenario: Retired requirements have no successor
    Given the project's intent requirements
    When the user inspects the requirements retired as removed DRAs
    Then none of them names a successor, except the one superseded by the locked-container requirement

  Scenario: A locked-container requirement carries the lock-down guarantee
    Given the project's intent requirements
    When the user looks for the active requirement about locked containers
    Then it states a read-only project, an internal network with an egress allowlist, and no-new-privileges
    And it does not mention DRAs

  Scenario: The locked-container requirement exists before the lock-down requirement is retired
    Given the project's intent requirements
    When the user inspects requirement "req-7eee"
    Then the locked-container requirement is active

  Scenario: Requirements outside the retired set are untouched
    Given the project's intent requirements
    When the user lists requirements that are not in the stale DRA set
    Then their statuses are unchanged
