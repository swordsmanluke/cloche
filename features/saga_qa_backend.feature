Feature: Saga module as a qa backend
  A project binds the saga module to the qa contract. Its ask-async,
  await-answer and read-answer workflows post, check and read answers through
  Saga. The blocking ask is covered by saga_ask_workflows.feature.

  Background:
    Given a project with "bind qa = saga" and SAGA_PROJECT set in the bind settings
    And a stub saga binary on PATH

  # --- L1: new module surface ---

  Scenario: The repository still validates after the rewrite
    When I run "cloche validate" on this repository
    Then the saga scenario command exits 0
