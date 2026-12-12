Feature: Repeat-failure signal names the failing step
  When a workflow keeps failing, the attention signal should name the step
  that actually failed, even when it ran in a nested child workflow.

  Scenario: A directly failing child step is named
    Given a top-level run whose child run failed at step "build"
    When the repeat-failure signal is produced
    Then the signal names the failing step "build"

  Scenario: A step failing in a nested grandchild run is named
    Given a top-level run whose grandchild run failed at step "publish"
    When the repeat-failure signal is produced
    Then the signal names the failing step "publish"

  Scenario: A failure several levels deep is still named
    Given a top-level run whose great-grandchild run failed at step "deploy"
    When the repeat-failure signal is produced
    Then the signal names the failing step "deploy"

  Scenario: No descendant run has a failed step
    Given a top-level run with no failed descendant runs
    When the repeat-failure signal is produced
    Then the signal reports the failing step as unknown
    And the signal is still produced

  Scenario: Successful descendants are not blamed
    Given a top-level run with a succeeded child run and a grandchild run failed at step "test"
    When the repeat-failure signal is produced
    Then the signal names the failing step "test"
