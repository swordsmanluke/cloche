Feature: Remove the meta-meta trim feature from the cancel test cleanup
  The trim feature and its step file were not asked for and grep the source
  text of other feature files. The two steps the cleanup feature still needs
  live in the cleanup feature's own step file.

  Scenario: The trim feature file is no longer tracked
    When the reviewer lists the files tracked by git under features
    Then the meta trim feature file is not among them

  Scenario: The trim step definitions file is no longer tracked
    When the reviewer lists the files tracked by git under features
    Then the meta trim step definitions file is not among them

  Scenario: The cleanup feature has no undefined steps
    When the reviewer runs the cancel test meta cleanup feature on its own
    Then every step of it is defined
    And none of its scenarios is reported as undefined

  Scenario: The cleanup feature still checks the generic adapter cancel feature
    When the reviewer runs the cancel test meta cleanup feature on its own
    Then its scenarios pass
    And the generic adapter cancel feature still has a scenario that cancels a step and kills its child processes
