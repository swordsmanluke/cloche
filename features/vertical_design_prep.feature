Feature: Vertical workflow design-prep stage (Phase 0.5)
  As a cloche project maintainer running the vertical development workflow
  I want a Phase 0.5 design stage inserted before plan-feature
  So that significant features get a reviewed design doc before any implementation begins

  # ─── L1: Workflow DSL topology ─────────────────────────────────────────────

  Scenario: vertical-finalize merges the design branch before test-plan
    Given a vertical feature named "my-feat"
    And the remote has a branch "vertical/my-feat/design"
    And the remote has a branch "vertical/my-feat/test-plan"
    When vertical-finalize runs for "my-feat"
    Then the design branch is merged before the test-plan branch

  Scenario: prepare-test-plan-branch bases off design_branch when set in KV
    Given a vertical feature named "my-feat"
    And the KV store has "design_branch" set to "vertical/my-feat/design"
    When the prepare-test-plan-branch script runs for "my-feat"
    Then the new test-plan branch is created off "vertical/my-feat/design"
