Feature: The failure summary finds the failing step in child runs
  When a task's attempt has a host run and a child run and "land" fails inside
  the child run, `cloche failure-summary` names that step and shows its output,
  as docs/USAGE.md promises ("the deepest failed child run's step"), the same
  as the repeat-failure signal does.

  Scenario: The summary names the step that failed in the child run and gives its cause
    Given a task whose failed attempts each have a host run and a child run where "land" failed
    And the child run's "land" step output ends in "error: could not apply 1a2b3c4"
    When the user runs "cloche failure-summary" for the child-run task
    Then the child-run failure-summary command succeeds
    And the child-run summary names the failing step "land"
    And the child-run summary contains "error: could not apply 1a2b3c4"
    And the child-run summary does not name the step "unknown"

  Scenario: The step log is read from the child run that owned the failing step
    Given a task whose failed attempts each have a host run and a child run where "land" failed
    And the host run has its own output for a different step, ending in "host-only: unrelated line"
    And the child run's "land" step output ends in "REBASE CONFLICT in internal/foo.go"
    When the user runs "cloche failure-summary" for the child-run task
    Then the child-run summary contains "REBASE CONFLICT in internal/foo.go"
    And the child-run summary does not contain "host-only: unrelated line"

  Scenario: Only the last 20 lines of the child run's step output are shown
    Given a task whose failed attempts each have a host run and a child run where "land" failed
    And the child run's "land" step output has 60 lines ending in "FATAL: final cause"
    When the user runs "cloche failure-summary" for the child-run task
    Then the child-run summary contains "FATAL: final cause"
    And the child-run summary contains the 20th line from the end of the child output
    And the child-run summary does not contain the 21st line from the end of the child output

  Scenario: A child-run failure with no captured output still names the step
    Given a task whose failed attempts each have a host run and a child run where "land" failed
    And the child run's "land" step has no captured output
    When the user runs "cloche failure-summary" for the child-run task
    Then the child-run failure-summary command succeeds
    And the child-run summary names the failing step "land"
    And the child-run summary does not name the step "unknown"
    And the child-run summary says that no step output was captured

  Scenario: The failure summary for a failure in the host run keeps working
    Given a task whose latest attempt failed in its host run at step "land" with output ending in "FATAL: base branch moved during land"
    When the user runs "cloche failure-summary" for the child-run task
    Then the child-run summary names the failing step "land"
    And the child-run summary contains "FATAL: base branch moved during land"
