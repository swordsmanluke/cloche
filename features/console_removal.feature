Feature: The old console UI is gone and every page still works
  As an operator I no longer have the old console's Requirements, Ledger and
  per-project Containers views behind the dashboard, and nothing I still use
  has changed.

  # Design: docs/design/web-redesign.md. Rulings: CLOCHE-Q362, CLOCHE-Q363.
  # The Tasks tab at /{project} becomes the Status sections for the project (L2 of the Tasks tab states).

  # --- L1: the dropped views' routes are removed ---

  Scenario: Every dashboard page works after the old views are removed
    Given a swept dashboard with a project "cloche" that has tasks, runs, workflows and modules
    When the operator visits each of these swept dashboard pages:
      | page      |
      | Status    |
      | Trends    |
      | System    |
      | Tasks     |
      | Workflows |
      | Modules   |
      | Task      |
      | Run       |
    Then each swept dashboard page shows its own content with no script errors
    And no swept dashboard page asks the daemon for anything that is not found
