@wrapped_cloche-0hi
Feature: A container workflow step with repos widens the parent for fixes outside its subset
  A "workflow" step inside a container workflow may carry a "repos" list. Its
  sub-workflow runs in its own container seeded with the parent's work so far.
  Its fixes are copied back into the parent, and a fix outside the parent's
  subset widens the parent by the whole unit, so everything lands through the
  parent's own extraction.

  Background:
    Given a container-step monorepo "mono" where "billing" depends on "money-lib", beside "ledger"
    And a container workflow "billing-task" with "implement", a "check" workflow step and "finish"

  @L2
  Scenario: A fix outside the parent's subset widens the parent and lands through it
    Given "implement" changed "services/billing/billing.go" in the billing container
    And the container-step "check" declares repos "mono"
    When the check agent fixes "services/ledger/ledger.go" and succeeds
    Then the check container was seeded with the billing change
    And the billing container holds the whole "ledger" component with the fix
    And the billing extraction lands both the billing change and the ledger fix
