Feature: the "module" block and which modules are loaded
  `module <name> { env.X = "literal" }` at the top level of
  .cloche/project.cloche loads an installed module. So does a bind that targets
  it, in any scope of the project or of another loaded module. Any other
  installed module is ignored: it cannot be referenced or run, and `cloche
  validate` and `cloche doctor` do not check it.
  Design: docs/plans/2026-12-06-module-workflows-design.md §2.

  # Layer map: L1 = DSL, loaded set, validate/doctor; L2 = module-block env.

  # ── L1: which modules are loaded ──────────────────────────────────────────

  Scenario Outline: an installed module with neither block nor bind cannot be referenced
    Given an mblk installed module "slack" exporting "ask"
    And an mblk host workflow "dev" calling "slack::ask"
    When the mblk user runs "<command>"
    Then the mblk command fails saying module "slack" is not loaded and to add its block to project.cloche

    Examples:
      | command          |
      | cloche validate  |
      | cloche run dev   |

  Scenario Outline: an ignored module is not checked until it is loaded
    Given an mblk installed module "audit" with a missing host binary, an unset credential, no README and an export named "handle-notification"
    When the mblk user runs "<command>"
    Then the mblk output says nothing about module "audit"
    When the mblk project.cloche contains "module audit { }"
    And the mblk user runs "<command>"
    Then the mblk output reports the problems of module "audit"

    Examples:
      | command         |
      | cloche validate |
      | cloche doctor   |

  Scenario: a block that sets a listed credential draws the same warning as a bind
    Given an mblk installed module "slack" exporting "ask" listing the credential "SLACK_TOKEN"
    And the mblk workflow "dev" binds "ask = slack" setting "SLACK_TOKEN"
    When the mblk user runs "cloche validate"
    Then the mblk output warns about "SLACK_TOKEN"
    When the mblk bind is replaced by a module block for "slack" setting "SLACK_TOKEN"
    And the mblk user runs "cloche validate"
    Then the mblk output warns about "SLACK_TOKEN" in the same way

  # ── L2: module-block env ──────────────────────────────────────────────────

  Scenario Outline: a "m::w" call receives the module block's env
    Given an mblk installed module "slack" exporting <module kind> workflow "ask"
    And the mblk project.cloche contains "module slack { env.SLACK_CHANNEL = "#dev" }"
    And an mblk <caller kind> workflow "dev" calling "slack::ask"
    When the mblk user runs "cloche run dev"
    Then the mblk module step sees "SLACK_CHANNEL" as "#dev"

    Examples:
      | module kind | caller kind |
      | host        | host        |
      | host        | container   |
      | container   | host        |
      | container   | container   |

  Scenario: a root bind to another module does not give "m::w" its settings
    Given an mblk installed module "slack" exporting "ask"
    And an mblk installed module "saga" exporting "ask"
    And the mblk project.cloche binds "ask = saga" setting "SAGA_PROJECT" to "cloche"
    And the mblk project.cloche contains "module slack { }"
    And an mblk host workflow "dev" calling "slack::ask"
    When the mblk user runs "cloche run dev"
    Then the mblk module step does not see "SAGA_PROJECT"

  Scenario: block settings count as supplied for a contract's "env:" requirement
    Given an mblk installed module "slack" exporting "ask" whose contract requires env "MBLK_CHANNEL"
    And the mblk project.cloche contains "module slack { }"
    And an mblk host workflow "dev" calling "slack::ask"
    When the mblk user runs "cloche validate"
    Then the mblk output reports a finding about "MBLK_CHANNEL"
    When the mblk project.cloche contains "module slack { env.MBLK_CHANNEL = "#dev" }"
    And the mblk user runs "cloche validate"
    Then the mblk output says nothing about "MBLK_CHANNEL"
