Feature: waiting at a poll step inside a called workflow
  A container workflow can call a module workflow that waits at a poll step.
  The run waits without holding a loop slot, then carries on where it left off.
  Design: docs/plans/2026-12-06-module-workflows-design.md §5.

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
