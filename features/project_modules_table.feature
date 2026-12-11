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

  Scenario: The Modules tab lists the project's modules in a table
    When the visitor opens the modules tab of "cloche"
    Then the modules tab columns are "Module, Provides these workflows, Bound, Requires"
    And the modules tab lists each installed module with its name, a description, its workflow chips and its requirements
    And the modules tab count equals the number of rows
    And the modules tab has no project picker
    And the System page shows no modules table

  Scenario: A workflow chip opens that module's graph in the project's Workflows
    When the visitor opens the modules tab of "cloche"
    And the visitor follows the modules tab chip "list-tasks" in the "github-tasks" row
    Then the project's Workflows tab is shown with the "Modules" toggle chosen
    And the graph shown from the modules tab is "list-tasks" from "github-tasks"

  Scenario: A link to a module workflow that does not exist shows the default Workflows view
    When the visitor follows a modules tab link to workflow "nope" of module "missing" in "cloche"
    Then the project's Workflows tab shows the same view as when opened without a link target

  Scenario: The table fits narrow and wide screens and does not rely on colour
    When the visitor opens the modules tab of "cloche"
    Then at widths 375 and 1440 pixels the modules table scrolls inside its panel and the page does not overflow
    And every modules tab Bound pill states "All N bound", "N of M" or "Not bound" in words

  # --- L2: the project's real modules ---

  Scenario: The table matches the modules the project has installed
    Given the modules tab project "cloche" also has a local path module "house-rules" described as "Team review rules" providing "lint" with no requirements
    When the visitor opens the modules tab of "cloche"
    Then the modules tab lists the same modules in the same order as "cloche module list"
    And each modules tab row shows the description, workflows and requirements its module declares
    And the modules tab row "house-rules" shows a dash under Requires
    And the modules tab count equals the number of rows

  Scenario: A project without modules says how to add one
    Given a modules tab project "empty" with no modules installed
    When the visitor opens the modules tab of "empty"
    Then the modules tab says there are no modules and suggests "cloche module add"
    And the modules tab count is 0

  Scenario: A module that cannot be loaded is explained
    Given the "saga" module of modules tab project "cloche" has a broken module.toml
    When the visitor opens the modules tab of "cloche"
    Then the modules tab shows why the modules could not be loaded and suggests "cloche validate"
    And the modules tab does not claim there are no modules

  # --- L3: real bind resolution ---

  Scenario: The Bound pill says how many of a module's workflows the project binds
    Given modules tab project "cloche" binds every "saga" workflow
    And modules tab project "cloche" binds "list-tasks" and "claim-task" to "beads-tasks"
    When the visitor opens the modules tab of "cloche"
    Then the modules tab Bound pills read:
      | module       | pill        |
      | beads-tasks  | 2 of 6      |
      | github-tasks | Not bound   |
      | saga         | All 3 bound |
    And the modules tab pill "2 of 6" is muted

  Scenario Outline: A bind counts wherever the project declares it
    Given modules tab project "cloche" binds "saga" with <bind>
    When the visitor opens the modules tab of "cloche"
    Then the modules tab Bound pill for "saga" reads "<pill>"

    Examples:
      | bind                                      | pill        |
      | a group bind in project.cloche            | All 3 bound |
      | one workflow bound for a whole file       | 1 of 3      |
      | one workflow bound inside a workflow      | 1 of 3      |
      | one workflow bound on a single step       | 1 of 3      |
