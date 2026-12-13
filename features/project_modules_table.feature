Feature: Modules table on a project's pages
  As an operator I open a project's Modules tab and see which modules it has,
  what workflows each one provides, whether they are bound and what each needs.

  Background:
    Given a modules tab daemon with a project "cloche" that has these modules installed:
      | module       | workflows                                                                       | requires              |
      | beads-tasks  | list-tasks, claim-task, close-task, release-task, create-task, update-task      | bd · jq               |
      | github-tasks | list-tasks, claim-task, close-task, release-task, create-task, update-task      | gh · jq · GH_TOKEN    |
      | saga         | ask, await-answer, read-answer                                                  | saga · jq             |

  # --- L1: the table and its workflow chips ---

  Scenario: The table fits narrow and wide screens and does not rely on colour
    When the visitor opens the modules tab of "cloche"
    Then at widths 375 and 1440 pixels the modules table scrolls inside its panel and the page does not overflow
    And every modules tab Bound pill states "All N bound", "N of M" or "Not bound" in words

  # --- L2: the project's real modules ---
