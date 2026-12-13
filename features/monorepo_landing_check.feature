@wrapped_cloche-6fh
Feature: A subset run can only land changes inside its landable paths
  A run that was given part of a monorepo may land edits to its selected components,
  their depends_on components and the repository's shared paths. Any other changed
  path fails extraction, naming every such path, and the container is kept.

  Background:
    Given a monorepo with components "billing" depending on "money-lib", "ledger", and shared path "go.mod"

  @L1
  Scenario: An edit to a dependency component lands
    Given a subset run selected for "billing"
    When the agent edits a file under "libs/money" and a file under "services/billing"
    And the subset run is extracted
    Then extraction succeeds
    And the result branch changes both files and nothing else

  @L1
  Scenario: Two subset runs on disjoint components finalize back to back
    Given a subset run selected for "billing" and another selected for "ledger"
    When each agent edits a file in its own component
    And both runs are extracted and finalized one after the other
    Then main contains both edits

  @L2
  Scenario: Resuming a run rebuilds the same subset and applies the same landing check
    Given a subset run selected for "billing" that stopped before extraction
    When the run is resumed
    Then the rebuilt container holds exactly the same paths as the original
    And extraction after the resume fails on an outside path exactly as it would have before

  @L2
  Scenario: A component run is attributed to its repository and adds no console tab
    Given a subset run selected for "billing"
    When the run's attribution is resolved
    Then the run belongs to the repository that declares "billing"
    And no console tab named "billing" exists
