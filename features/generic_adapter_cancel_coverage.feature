Feature: Generic adapter cancellation is covered by tests that build everywhere
  The cancellation behaviour of the generic agent adapter is verified by its own
  package tests and by a tightened feature suite that compiles on every platform.

  Scenario: The already-exited scenario really cancels after Execute returns
    Given a generic adapter step that has already finished
    When the context is cancelled after Execute returned
    Then the earlier successful result is unchanged
    And nothing panics or reports an error
