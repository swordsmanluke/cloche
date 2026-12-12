Feature: Requirements req-32fa, req-4658 and req-2797 no longer mention DRAs
  The remaining intent requirements are hand-edited through `cloche intent edit`
  so they describe only what still exists. Ruling (CLOCHE-Q384, A389): the /mcp
  token is dropped from req-32fa, which names only the per-project signal token.

  Scenario: req-32fa names only the per-project signal token
    Given the project's intent requirements for the wording trim
    When the user reads requirement "req-32fa" for the wording trim
    Then it names the per-project signal token as the credential that remains
    And it names no per-run /mcp token and no per-wake-up credential

  Scenario: req-32fa no longer carries the dras domain or DRA hints
    Given the project's intent requirements for the wording trim
    When the user reads requirement "req-32fa" for the wording trim
    Then its domains are "web-dashboard" and "security-safety"
    And none of its hints mention a DRA or the /mcp token

  Scenario: req-32fa's Why no longer states DRA limits
    Given the project's intent requirements for the wording trim
    When the user reads requirement "req-32fa" for the wording trim
    Then its Why still explains that routes with their own credential stay guarded
    And its Why does not mention DRAs

  Scenario: req-4658 no longer lists DRA wake-ups among the stopped launches
    Given the project's intent requirements for the wording trim
    When the user reads requirement "req-4658" for the wording trim
    Then it says the budget cap stops the loop and timed work
    And it does not mention DRAs

  Scenario: req-4658 keeps the rest of its budget-cap behaviour
    Given the project's intent requirements for the wording trim
    When the user reads requirement "req-4658" for the wording trim
    Then manual "cloche run" still works with a warning
    And in-flight runs still get a grace period and are parked, not killed
    And "emergency_overflow" is still described

  Scenario: Manual cloche run still works with a warning when the cap is hit
    Given the daemon-wide budget cap has been reached
    When the user runs "cloche run" manually
    Then the run is launched
    And a budget-cap warning is shown

  Scenario: req-2797's Why no longer mentions DRAs
    Given the project's intent requirements for the wording trim
    When the user reads requirement "req-2797" for the wording trim
    Then its Why does not mention DRAs
    And its requirement text is otherwise unchanged

  Scenario: No DRA mention is left in the three requirement files
    Given the project's intent requirements for the wording trim
    When the tracked files for "req-32fa", "req-4658" and "req-2797" are searched for DRA wording
    Then no match is found

  Scenario: The edited requirements stay active and valid
    Given the project's intent requirements for the wording trim
    When the user lists the requirements for the wording trim
    Then "req-32fa", "req-4658" and "req-2797" are listed as active
    And each of them is marked as edited by the user
    And each of them still parses with its original id and provenance
