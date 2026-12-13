Feature: Intent scanner and requirement injection are removed
  The Intent Continuity feature (requirements extraction, the intent scanner and
  prompt injection) is removed outright, with no deprecation shims.

  Scenario: A project with an [intent] config table runs normally
    Given an intent-removal project whose config contains an "[intent]" table
    When the intent-removal user runs "cloche validate"
    Then intent-removal validation succeeds without any intent warning

  Scenario: A workflow with an intent_tracking key runs normally
    Given an intent-removal workflow that sets "intent_tracking"
    When the intent-removal user runs "cloche validate"
    Then intent-removal validation does not fail because of the key
