Feature: The dras domain is removed from the intent domain registry
  As a maintainer
  I want the obsolete dras domain gone from the intent configuration
  So that the intent tooling no longer references code and docs that were deleted

  Scenario: The domain registry no longer lists dras
    Given the intent domain registry
    Then it has no domain named "dras"

  Scenario: The registry lists no paths of the removed DRA code
    Given the intent domain registry
    Then no domain path mentions "internal/dra", "docs/dras.md", ".cloche/dras" or "internal/draauth"

  Scenario: The intent scan state no longer tracks docs/dras.md
    Given the intent scan state
    Then it has no hash for "docs/dras.md"

  Scenario: Active intent configuration does not mention dras
    Given the tracked files under ".cloche/intent" other than retired requirements
    Then none of them mention "dras"

  Scenario: Remaining domains are kept
    Given the intent domain registry
    Then it still lists the "workflow-dsl", "cli" and "daemon-host-orchestration" domains

  Scenario: Intent checks pass on the cleaned registry
    Given the cleaned intent domain registry
    When the intent checks run
    Then they report no unknown-domain errors for active requirements

  Scenario: A requirement naming an unknown domain is reported clearly
    Given an active requirement that names the domain "dras"
    When the intent checks run
    Then the unknown domain "dras" is reported against that requirement
