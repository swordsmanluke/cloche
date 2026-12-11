Feature: "::" references to module workflows
  `workflow_name = "m::w"` calls export w of module m directly: no bind,
  including bind!, is consulted. Binds accept `module::workflow` and the old
  `module:workflow`. A bare name resolves to the winning bind, then a project
  workflow, then a built-in, never to an unbound module.
  Design: docs/plans/2026-12-06-module-workflows-design.md §1.

  # Layer map: L1 = DSL and `cloche validate`; L2 = running m::w steps.
  # Every fixture module has a `module` block, so it is loaded (see module_blocks.feature).

  # ── L1: DSL and cloche validate ───────────────────────────────────────────

  Scenario Outline: host and container workflows referencing module workflows pass validate
    Given an mref module "slack" exporting "ask"
    And an mref <kind> workflow "dev" with binds "<binds>" and a step "ask" calling "<call>"
    When the mref user runs "cloche validate"
    Then the mref validation succeeds

    Examples:
      | kind      | binds                 | call       |
      | host      |                       | slack::ask |
      | container |                       | slack::ask |
      | host      | bind ask = slack::ask | ask        |
      | host      | bind ask = slack:ask  | ask        |

  Scenario Outline: a reference that cannot be resolved fails validate with the design's message
    Given an mref module "slack" exporting "ask" with a private workflow "helper"
    And an mref module "saga" exporting "ask"
    And an mref host workflow "dev" with binds "<binds>" and a step "ask" calling "<call>"
    When the mref user runs "cloche validate"
    Then the mref validation fails with: <message>

    Examples:
      | binds                 | call          | message                                                 |
      |                       | slack::helper | workflow "dev" step "ask": module "slack" does not export "helper" |
      | bind! post = saga:ask | slack::post   | workflow "dev" step "ask": module "slack" does not export "post"   |

  Scenario: a bare name is never filled by a module that is not bound
    Given an mref module "slack" exporting "ask"
    And an mref host workflow "dev" with binds "" and a step "ask" calling "ask"
    When the mref user runs "cloche validate"
    Then the mref validation fails with: workflow "dev" step "ask": undefined workflow "ask" (module slack declares it: add `bind ask = slack` or write "slack::ask")

  Scenario: two group binds in one scope providing the same workflow need an explicit choice
    Given an mref module "saga" exporting "ask, await-answer, read-answer"
    And an mref module "slack" exporting "ask, await-answer, read-answer"
    And an mref host workflow "dev" with binds "bind qa = saga; bind qa = slack" and a step "ask" calling "ask"
    When the mref user runs "cloche validate"
    Then the mref validation fails with: workflow "dev" step "ask": "ask" is provided by bound modules saga and slack: write "saga::ask" or "slack::ask"
    When the mref step "ask" is changed to call "saga::ask"
    And the mref user runs "cloche validate"
    Then the mref validation succeeds
    When the mref step "ask" is changed to call "ask"
    And the mref binds of workflow "dev" are changed to "bind qa = saga; bind qa = slack; bind ask = slack"
    And the mref user runs "cloche validate"
    Then the mref validation succeeds

  Scenario Outline: a malformed workflow_name fails validate
    Given an mref module "slack" exporting "ask"
    And an mref host workflow "dev" with binds "" and a step "ask" calling "<call>"
    When the mref user runs "cloche validate"
    Then the mref validation fails with an error mentioning "<mention>"

    Examples:
      | call             | mention    |
      | slack:ask        | slack::ask |
      | ::ask            | ::ask      |
      | slack::          | slack::    |
      | slack::ask::more | ::         |

  Scenario: inside a module, "::" reaches private workflows and caller-only slots stay a warning
    Given an mref module "slack" exporting "ask" with a private workflow "helper"
    And the mref module "slack" export "ask" calls "slack::helper" and "caller-slot"
    And an mref host workflow "dev" with binds "" and a step "ask" calling "slack::ask"
    When the mref user runs "cloche validate"
    Then the mref validation succeeds
    And the mref validation warns about "caller-slot"

  Scenario: contract checks apply to "m::w" as they do to a bound bare name
    Given an mref module "slack" exporting "ask" whose contract requires kv "questions_file"
    And an mref host workflow "dev" with binds "bind ask = slack" and a step "ask" calling "ask"
    When the mref user runs "cloche validate"
    Then the mref validation reports a finding about "questions_file"
    When the mref step "ask" is changed to call "slack::ask"
    And the mref binds of workflow "dev" are changed to ""
    And the mref user runs "cloche validate"
    Then the mref validation reports the same finding about "questions_file"

  Scenario Outline: a module may not export a built-in workflow name, a project may override it
    Given an mref module "rogue" exporting "<builtin>"
    When the mref user runs "cloche validate"
    Then the mref validation fails with an error mentioning "rogue" and "<builtin>"
    When the mref module "rogue" is removed
    And an mref project workflow overrides the built-in "<builtin>"
    And the mref user runs "cloche validate"
    Then the mref validation succeeds

    Examples:
      | builtin             |
      | intent-scan         |
      | handle-notification |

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
      | host      |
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

  Scenario Outline: the module that runs follows the reference, not an unrelated bind
    Given an mref module "slack" exporting "ask"
    And an mref module "saga" exporting "ask"
    And an mref <kind> workflow "dev" with binds "<binds>" and a step "ask" calling "<call>"
    When the mref user runs workflow "dev"
    Then the mref run succeeds
    And the mref "ask" that ran belongs to module "slack"

    Examples:
      | kind      | binds                 | call       |
      | host      | bind! ask = saga      | slack::ask |
      | container | bind! ask = saga      | slack::ask |
      | host      | bind ask = slack:ask  | ask        |
      | host      | bind ask = slack::ask | ask        |
