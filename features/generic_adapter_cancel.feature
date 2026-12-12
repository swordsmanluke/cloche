Feature: Generic agent adapter cancels steps portably
  The generic agent adapter must stop a cancelled step's whole process tree on
  unix, and must still compile on platforms without process groups.

  Scenario: Cancelling a long-running step returns promptly
    Given a generic adapter step that runs "sh -c 'sleep 30'"
    When the step's context is cancelled after it has started
    Then Execute returns within a few seconds
    And Execute reports a cancellation outcome

  Scenario: Cancelling kills child processes of the step
    Given a generic adapter step whose shell spawns a background sleeper
    When the step's context is cancelled after it has started
    Then the background sleeper process is no longer running

  Scenario: Cancelling a step that already exited is not an error
    Given a generic adapter step that finishes immediately
    When the step's context is cancelled after it has exited
    Then no "no such process" error is reported

  Scenario: A step that completes normally is unaffected
    Given a generic adapter step that runs "sh -c 'echo ok'"
    When the step runs to completion
    Then Execute succeeds with output containing "ok"

  Scenario: The generic adapter builds for Windows
    When the generic adapter package is cross-compiled for windows
    Then the build succeeds
