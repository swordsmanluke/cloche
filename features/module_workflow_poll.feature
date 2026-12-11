Feature: waiting at a poll step inside a called workflow
  A container workflow can call a module workflow that waits at a poll step.
  The run waits without holding a loop slot, then carries on where it left off.
  Design: docs/plans/2026-12-06-module-workflows-design.md §5.

  # Layer map: L1 = one call that waits and returns (explicit timeout on the
  # calling step, inner step names unlike the caller's); L2 = call-path keys and
  # derived timeouts.
  # The answer source is the fakeAskModule fixture: a module "fakeask" whose
  # export "ask" has a poll step that checks for a marker file.

  # ── L1: one call that waits and returns ───────────────────────────────────

  Scenario Outline: a called module workflow waits for its answer and returns to the caller
    Given an mpoll container workflow that writes a file, calls "fakeask::ask", then reads the file
    When the mpoll workflow is started <how>
    Then the mpoll run is reported as "waiting"
    And the mpoll calling container is still running with the file in its workspace
    When the mpoll answer arrives
    Then the mpoll run succeeds
    And the mpoll step after the call read the file written before it

    Examples:
      | how                    |
      | by a host workflow     |
      | directly by cloche run |

  Scenario: a failed answer returns "fail" to the calling workflow
    Given an mpoll container workflow that calls "fakeask::ask" and wires its "fail" result to a recovery step
    When the mpoll workflow is started by a host workflow
    And the mpoll answer arrives as a failure
    Then the mpoll recovery step ran

  Scenario: a module's poll script sees its module directory and bind settings
    Given an mpoll bind of "ask" to "fakeask" with a setting
    And an mpoll container workflow that calls "ask"
    When the mpoll workflow is started by a host workflow
    And the mpoll answer arrives
    Then the mpoll run succeeds
    And the mpoll poll script saw the module directory of "fakeask" and the bind setting

  Scenario: a loop-dispatched run is checked and finishes with the loop stopped
    Given an mpoll loop task whose workflow calls "fakeask::ask"
    And the mpoll loop is stopped before the run reaches the poll step
    Then the mpoll poll script is checked at least once
    When the mpoll answer arrives
    Then the mpoll run succeeds

  Scenario: a waiting run frees its loop slot and keeps its task claimed
    Given an mpoll loop with concurrency 1 and two ready tasks whose workflows call "fakeask::ask"
    When the mpoll loop is started
    Then the mpoll runs of both tasks are reported as "waiting" at the same time
    And the mpoll calling containers of both tasks are still running
    And the mpoll tasks stay claimed and neither is started a second time

  # ── L2: repeated and nested calls, derived timeouts ───────────────────────

  Scenario: two calls of the same workflow in one run wait and log separately
    Given an mpoll container workflow that calls "fakeask::ask" in two separate steps
    When the mpoll workflow is started by a host workflow
    And the mpoll answer to the first call arrives
    Then the mpoll run is reported as "waiting"
    And the mpoll second call has not received the first call's answer
    When the mpoll answer to the second call arrives
    Then the mpoll run succeeds
    And the mpoll run's logs show each call's output separately

  Scenario: an inner step named like a caller's step keeps its own wait and log
    Given an mpoll caller poll step named like the poll step inside "fakeask::ask"
    And an mpoll container workflow that runs that step and then calls "fakeask::ask"
    When the mpoll workflow is started by a host workflow
    And the mpoll answer to the caller's own step arrives
    Then the mpoll run is reported as "waiting"
    When the mpoll answer arrives
    Then the mpoll run succeeds
    And the mpoll run's logs show the caller's step and the inner step separately

  Scenario Outline: a calling step without a timeout is limited by the called workflow's own steps
    Given an mpoll calling step with no timeout that reaches a 2h poll step through <reference>
    When the mpoll workflow is started by a host workflow
    Then the mpoll calling step's time limit is at least 2h

    Examples:
      | reference                                  |
      | a "::" module workflow                     |
      | a bound module workflow                    |
      | a module workflow that calls another one   |
