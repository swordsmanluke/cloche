Feature: Repeat-failure signal names the step that failed
  The repeat-failure attention signal is keyed and titled by task and failing
  step. Run listings carry no step data, so the step must be loaded from the
  run's captures; otherwise every signal reads "<task>:unknown" and per-step
  de-duplication is defeated.

  Scenario: The signal names the failing step when run listings carry no steps
    Given a project whose task failed its latest attempt twice at step "test"
    And the stored runs have no step executions but their captures record "test" as failed
    When the repeat-failure signal is computed for the task
    Then the signal's key is "<task>:test"
    And the signal's title names the step "test"
    And the step "unknown" appears nowhere in the signal

  Scenario: Steps of descendant runs of the failed attempt are used
    Given a task whose latest failed attempt has a host run and a child run
    And only the child run's captures record the failing step "build"
    When the repeat-failure signal is computed for the task
    Then the signal's key is "<task>:build"

  Scenario: Failures at different steps give separate signals
    Given a task that failed at step "test" in one attempt and at step "lint" in the next
    When the repeat-failure signal is computed for each attempt
    Then the two signals have different keys

  Scenario: A run with no capture data still produces a signal
    Given a task whose latest failed attempt has runs without any captures
    When the repeat-failure signal is computed for the task
    Then a signal is still raised for the task
    And its step is reported as "unknown"

  Scenario: Existing repeat-failure behaviour keeps working when steps are already present
    Given a task whose runs already carry step executions with a failing step "deploy"
    When the repeat-failure signal is computed for the task
    Then the signal's key is "<task>:deploy"
