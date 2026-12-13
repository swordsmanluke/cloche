Feature: Land failure cause is reported in the failure signal and the task comment
  A task that keeps failing at its "land" step, the repeat-failure signal and
  the comment left on the task when it is unclaimed must say why: the failing
  step is named correctly (not "unknown") and the last lines of that step's
  output, such as the "error:", "REBASE CONFLICT" or "FATAL:" line from
  land-task.sh, are attached.

  Scenario: The signal names the land step and carries its error line
    Given a task whose latest attempts failed at step "land" with output ending in "error: could not apply 1a2b3c4"
    When the land-cause repeat-failure signal is computed
    Then the signal names the failing step "land"
    And the signal evidence contains "error: could not apply 1a2b3c4"
    And the signal evidence does not contain the step "unknown"

  Scenario Outline: Each kind of land failure line reaches the signal
    Given a task whose latest attempts failed at step "land" with output ending in "<line>"
    When the land-cause repeat-failure signal is computed
    Then the signal evidence contains "<line>"

    Examples:
      | line                                   |
      | REBASE CONFLICT in internal/foo.go     |
      | FATAL: base branch moved during land   |
      | error: failed to push some refs        |

  Scenario: Only the last 20 lines of the step output are attached
    Given a task whose latest attempts failed at step "land" with 60 lines of output ending in "FATAL: final cause"
    When the land-cause repeat-failure signal is computed
    Then the signal evidence contains "FATAL: final cause"
    And the signal evidence contains the 20th line from the end of the output
    And the signal evidence does not contain the 21st line from the end of the output

  Scenario: The failure summary for the task names the step and gives the cause
    Given a task whose latest attempt failed at step "land" with output ending in "REBASE CONFLICT in internal/foo.go"
    When the user runs "cloche failure-summary" for the task
    Then the failure-summary command succeeds
    And the summary output names the failing step "land"
    And the summary output contains "REBASE CONFLICT in internal/foo.go"
    And the summary output does not contain the step "unknown"

  Scenario: The failure summary holds only the last 20 lines of the step output
    Given a task whose latest attempt failed at step "land" with 60 lines of output ending in "FATAL: final cause"
    When the user runs "cloche failure-summary" for the task
    Then the summary output contains "FATAL: final cause"
    And the summary output contains the 20th line from the end of the output
    And the summary output does not contain the 21st line from the end of the output

  Scenario: The cause is found when the land step ran in a child run
    Given a task whose failed attempt has a host run and a child run
    And only the child run's captured "land" step output ends in "error: could not apply 1a2b3c4"
    When the land-cause repeat-failure signal is computed
    Then the signal names the failing step "land"
    And the signal evidence contains "error: could not apply 1a2b3c4"

  Scenario: A failure with no captured output still gives a signal and a summary
    Given a task whose latest attempts failed at step "land" with no captured output
    When the land-cause repeat-failure signal is computed
    Then the signal names the failing step "land"
    And the signal evidence does not contain the step "unknown"
    When the user runs "cloche failure-summary" for the task
    Then the failure-summary command succeeds
    And the summary output names the failing step "land"
    And the summary output does not contain the step "unknown"
    And the summary output says that no step output was captured
