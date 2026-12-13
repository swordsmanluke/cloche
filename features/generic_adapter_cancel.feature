Feature: Generic agent adapter cancels steps portably
  The generic agent adapter must stop a cancelled step's whole process tree on
  unix, and must still compile on platforms without process groups.

  Scenario: Cancelling a step that already exited is not an error
    Given a generic adapter step that finishes immediately
    When the step's context is cancelled after it has exited
    Then no "no such process" error is reported
