@wrapped_cloche-hjr
Feature: A host workflow step chooses its own repositories and components
  A "workflow" step in a host workflow may carry a "repos" list. Its sub-workflow
  runs in its own container holding exactly that selection, starts from the work
  published so far, and lands its fixes on the branch that "merge" consumes.

  Background:
    Given a step-repos monorepo "mono" where "billing" depends on "money-lib", beside "ledger", sharing "go.mod"
    And a host workflow that runs "develop", then a "check" workflow step, then "merge"

  @L2
  Scenario: A host-placed fix lands on the branch merge consumes, with the earlier work
    Given "develop" published a change to "services/billing/billing.go"
    And the "check" step declares repos "mono"
    When the check agent fixes "services/ledger/ledger.go" and succeeds
    Then the check container started from the tip that "develop" published
    And "child_branch" holds both the develop change and the check fix
    And after "merge" the base branch holds both the develop change and the check fix
