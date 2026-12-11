@wrapped_cloche-hjr
Feature: A host workflow step chooses its own repositories and components
  A "workflow" step in a host workflow may carry a "repos" list. Its sub-workflow
  runs in its own container holding exactly that selection, starts from the work
  published so far, and lands its fixes on the branch that "merge" consumes.

  Background:
    Given a step-repos monorepo "mono" where "billing" depends on "money-lib", beside "ledger", sharing "go.mod"
    And a host workflow that runs "develop", then a "check" workflow step, then "merge"

  # ── L1: declaring, validating and dispatching ──────────────────────────────

  @L1
  Scenario: A step with repos holds exactly its own selection, not the attempt's
    Given the attempt was started with the repos selection "billing" for step-repos
    And the "check" step declares repos "ledger"
    When the "check" step is dispatched
    Then the check container's tree holds exactly the paths of "ledger" and "go.mod"
    And the check container's CLOCHE_REPOS is "ledger"
    And the check container's CLOCHE_SUBSET_PATHS lists the paths of "ledger" and "go.mod"

  @L1
  Scenario: Steps with different selections never share a container
    Given two workflow steps naming the same container id, one with repos "billing" and one with repos "mono"
    When both steps are dispatched
    Then each step runs in its own container
    And the "billing" step's tree does not hold "services/ledger"
    And the "mono" step's tree holds the whole repository
    And the "mono" step has no CLOCHE_SUBSET_PATHS

  @L1
  Scenario: A step without repos keeps the attempt's subset
    Given the attempt was started with the repos selection "billing" for step-repos
    And the "check" step declares no repos
    When the "check" step is dispatched
    Then the check container's tree holds exactly the paths of "billing", "money-lib" and "go.mod"
    And the check container's CLOCHE_REPOS is "billing"

  @L1
  Scenario: cloche validate accepts repositories and components on a host workflow step
    Given the "check" step declares repos "mono, billing"
    When the user validates the step-repos project
    Then step-repos validation succeeds

  @L1
  Scenario Outline: cloche validate rejects a step repos list it cannot honour
    Given a step-repos project with <defect>
    When the user validates the step-repos project
    Then step-repos validation fails mentioning "<message>"

    Examples:
      | defect                                            | message       |
      | a host workflow step with repos "billng"          | billng        |
      | a container workflow step with repos "billing"    | host workflow |

  @L1
  Scenario Outline: A step that cannot be given its repos takes its fail wiring
    Given a dispatch where <defect>
    When the step with repos is dispatched without validating first
    Then the step ends in its "fail" wiring with an error mentioning "<message>"
    And no container is started for that step

    Examples:
      | defect                                                 | message          |
      | the step names the unknown repository "billng"         | billng           |
      | the base commit has no path for component "ledger"     | services/ledger  |
      | the step with repos sits inside a container workflow   | host workflow    |

  # ── L2: seeding, landing and resume ────────────────────────────────────────

  @L2
  Scenario: A host-placed fix lands on the branch merge consumes, with the earlier work
    Given "develop" published a change to "services/billing/billing.go"
    And the "check" step declares repos "mono"
    When the check agent fixes "services/ledger/ledger.go" and succeeds
    Then the check container started from the tip that "develop" published
    And "child_branch" holds both the develop change and the check fix
    And after "merge" the base branch holds both the develop change and the check fix

  @L2
  Scenario: With no earlier container sub-workflow the step starts from the base commit
    Given no container sub-workflow has run before "check"
    And the "check" step declares repos "billing"
    When the check agent fixes "services/billing/billing.go" and succeeds
    Then the check container started from the run's base commit
    And "child_branch" holds the check fix on top of the base commit

  @L2
  Scenario: Earlier changes outside the step's set survive its extraction
    Given "develop" modified "services/ledger/ledger.go", added "services/ledger/new.go" and deleted "services/ledger/old.go"
    And the "check" step declares repos "billing"
    When the check agent fixes "services/billing/billing.go" and succeeds
    Then "child_branch" keeps all of develop's changes under "services/ledger"
    And "child_branch" holds the check fix

  @L2
  Scenario Outline: A failed step leaves child_branch at the earlier result
    Given "develop" published a change to "services/billing/billing.go"
    And the "check" step declares repos "billing"
    When <failure>
    Then the "check" step ends in "fail"
    And "child_branch" still points at the tip that "develop" published

    Examples:
      | failure                                                           |
      | the check agent edits "services/billing/billing.go" and then fails |
      | the check agent also edits "docs/outside.md" outside its set      |

  @L2
  Scenario: Merge still receives repositories the step did not select
    Given a project with separate repositories "api" and "web"
    And "develop" published changes to both "api" and "web"
    And the "check" step declares repos "api"
    When the check agent fixes a file in "api" and succeeds
    Then "child_branch:api" holds the develop change and the check fix
    And "child_branch:web" still points at the tip that "develop" published
    And after "merge" both repositories have their changes on the base branch

  @L2
  Scenario: Resuming the step's run rebuilds the same selection and seed
    Given "develop" published a change to "services/billing/billing.go"
    And the "check" step declares repos "billing"
    And the check run stopped before extraction
    And since then "child_branch" has moved and "billing" has gained the path "libs/extra" in config
    When the user resumes the check run
    Then the rebuilt check container holds the same paths as the original
    And the rebuilt check container started from the same seed commit as the original
