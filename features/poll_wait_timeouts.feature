Feature: waiting at a poll step does not count against a caller's timeout
  A workflow_name step may set a timeout far shorter than the time the workflow
  it calls spends waiting at a poll step, e.g. for a human answer. Only agent
  and script time counts. Design:
  docs/plans/2026-12-06-module-workflows-design.md §5 "Timeouts".

  # Layer map: L1 = a host workflow calling a workflow that polls (one level);
  # L2 = calls through a container workflow, two levels, and cloche run.
  # "Short limit" is a calling step's timeout that is shorter than the wait.

  # ── L1: one level ─────────────────────────────────────────────────────────

  Scenario Outline: every enclosing caller outlasts the wait
    Given a pwait chain of <levels> calls, each with a short limit, started <how>
    And the pwait innermost workflow waits at a poll step
    When the pwait answer arrives after the short limit has passed
    Then the pwait run succeeds
    And no pwait calling step reports "timeout"

    Examples:
      | levels | how                    |
      | one    | by a host workflow     |
      | one    | directly by cloche run |
      | two    | by a host workflow     |
      | two    | directly by cloche run |

  Scenario Outline: work that overruns after a nested wait still times out the caller
    Given a pwait chain of two calls, where only the <caller> call has a short limit, started by a host workflow
    And the pwait innermost workflow waits at a poll step and then runs <work> that overruns the limit
    When the pwait answer arrives after the short limit has passed
    Then the pwait <caller> calling step reports "timeout"

    Examples:
      | caller | work     |
      | outer  | a script |
      | inner  | an agent |
