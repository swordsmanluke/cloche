Feature: Repeat-failure signal names the failing step
  When a workflow keeps failing, the attention signal should name the step
  that actually failed, even when it ran in a nested child workflow.

  Scenario: Successful descendants are not blamed
    Given a top-level run with a succeeded child run and a grandchild run failed at step "test"
    When the repeat-failure signal is produced
    Then the signal names the failing step "test"
