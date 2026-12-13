Feature: "::" references to module workflows
  `workflow_name = "m::w"` calls export w of module m directly: no bind,
  including bind!, is consulted. Binds accept `module::workflow` and the old
  `module:workflow`. A bare name resolves to the winning bind, then a project
  workflow, then a built-in, never to an unbound module.
  Design: docs/plans/2026-12-06-module-workflows-design.md §1.

  # Layer map: L1 = DSL and `cloche validate`; L2 = running m::w steps.
  # Every fixture module has a `module` block, so it is loaded (see module_blocks.feature).

  # ── L2: running "m::w" steps ──────────────────────────────────────────────

  Scenario Outline: a "m::w" step runs to completion and is recorded on the calling run
    Given an mref module "slack" exporting "ask"
    And an mref <kind> workflow "dev" with binds "" and a step "ask" calling "slack::ask"
    When the mref user runs workflow "dev"
    Then the mref run succeeds
    And the mref calling run's logs include the inner steps of "slack::ask"
    And the mref child run id names "ask" and contains no "::"

    Examples:
      | kind      |
      | container |

  Scenario Outline: a "m::w" step may call a module's container workflow
    Given an mref module "slack" exporting container workflow "ask"
    And an mref <kind> workflow "dev" with binds "" and a step "ask" calling "slack::ask"
    When the mref user runs workflow "dev"
    Then the mref run succeeds
    And the mref inner step ran in a container
    And the mref child run id names "ask" and contains no "::"

    Examples:
      | kind      |
      | host      |
      | container |
