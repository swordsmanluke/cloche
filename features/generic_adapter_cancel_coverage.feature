Feature: Generic adapter cancellation is covered by tests that build everywhere
  The cancellation behaviour of the generic agent adapter is verified by its own
  package tests and by a tightened feature suite that compiles on every platform.

  Scenario: The adapter package tests cover cancelling a long-running step
    Given the generic adapter package tests
    When they cancel a "sleep 30" step after a short delay
    Then the step returns within a few seconds of the cancel

  Scenario: The adapter package tests cover cancelling a step with a background child
    Given the generic adapter package tests
    When they cancel a step that runs "sleep 30 & wait"
    Then the background child process is dead after the cancel

  Scenario: Unix-only adapter tests are excluded from Windows builds
    Given the generic adapter package tests use unix process signals
    When they are vetted for windows
    Then vet succeeds

  Scenario: The features suite vets cleanly for Windows
    Given the features suite
    When it is vetted for windows
    Then vet succeeds

  Scenario: The already-exited scenario really cancels after Execute returns
    Given a generic adapter step that has already finished
    When the context is cancelled after Execute returned
    Then the earlier successful result is unchanged
    And nothing panics or reports an error

  Scenario: A cancelled step's outcome is a failure caused by the cancel
    Given a generic adapter step that is still running
    When its context is cancelled
    Then the outcome is not success
    And the outcome is attributed to the cancellation, not to a normal exit
